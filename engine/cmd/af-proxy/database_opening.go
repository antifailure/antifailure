package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// How a PostgreSQL connection opens, read far enough to know which database
// was asked for.
//
// The relay always dialled one fixed address, and that is not one database
// where a provider answers many of them there and picks one from what the
// client says. A client that said something else was given something else. So
// the opening is read before any of it is passed on, and only a connection
// that asks for this route's database goes through. Nothing is decrypted and
// no certificate is replaced: what is read is what PostgreSQL and TLS send in
// the clear.

const (
	pgSSLRequest    = 80877103
	pgGSSENCRequest = 80877104
	pgCancelRequest = 80877102

	// PostgreSQL itself refuses a longer startup packet.
	pgMaxStartup = 10000
	// tlsMaxHello is well above a hello with post quantum key shares, and
	// bounds what one connection can make the sidecar hold.
	tlsMaxHello = 1 << 16
)

// databaseOpeningTimeout is how long a connection may take to say which
// database it wants. A var so that a test need not wait it out.
var databaseOpeningTimeout = 30 * time.Second

// refusedDatabase is a connection the relay did not pass on.
type refusedDatabase struct {
	reason string
	// secure says that the client is in a TLS handshake and reads an alert,
	// not a PostgreSQL error.
	secure bool
}

func (r *refusedDatabase) Error() string { return r.reason }

// openDatabase reads the opening of one connection and passes it on once it is
// known to ask for this route's database. It returns how many bytes it passed
// on. finished says that the exchange is over and nothing more may be relayed.
func openDatabase(client, upstream net.Conn, route provider.DatabaseRoute) (sent int64, finished bool, err error) {
	forward := func(b []byte) error {
		n, err := upstream.Write(b)
		sent += int64(n)
		return err
	}
	// A client asks for GSS encryption, for TLS, and then starts. A server
	// that declines is asked again in the next form, so this is a loop, and it
	// is bounded because no client needs more turns than there are forms.
	for turn := 0; turn < 4; turn++ {
		head := make([]byte, 8)
		if _, err := io.ReadFull(client, head[:1]); err != nil {
			if turn == 0 && errors.Is(err, io.EOF) {
				// Something looked whether the port answers and left.
				return sent, true, nil
			}
			return sent, true, err
		}
		if head[0] == tlsHandshake {
			err := openTLS(client, upstream, head[:1], route, forward)
			return sent, false, err
		}
		if _, err := io.ReadFull(client, head[1:]); err != nil {
			return sent, true, err
		}
		length := binary.BigEndian.Uint32(head[:4])
		if length < 8 || length > pgMaxStartup {
			return sent, true, &refusedDatabase{reason: "The connection did not open the way PostgreSQL does, so which database it wants cannot be known."}
		}
		packet := append(head, make([]byte, length-8)...)
		if _, err := io.ReadFull(client, packet[8:]); err != nil {
			return sent, true, err
		}
		switch code := binary.BigEndian.Uint32(packet[4:8]); {
		case code == pgGSSENCRequest && length == 8:
			// Declined here and never passed on: after it the opening is
			// encrypted in a form that names no database. A client then goes
			// on with TLS or without, as it does with a server that has none.
			if _, err := client.Write([]byte("N")); err != nil {
				return sent, true, err
			}
		case code == pgSSLRequest && length == 8:
			if err := forward(packet); err != nil {
				return sent, true, err
			}
			answer := make([]byte, 1)
			if _, err := io.ReadFull(upstream, answer); err != nil {
				return sent, true, err
			}
			if _, err := client.Write(answer); err != nil {
				return sent, true, err
			}
			switch answer[0] {
			case 'S':
				err := openTLS(client, upstream, nil, route, forward)
				return sent, false, err
			case 'N':
			default:
				// The server answered with an error in place of a yes or a no.
				// The client hears it, and nothing more goes to the server.
				_, _ = io.Copy(client, upstream)
				return sent, true, nil
			}
		case code == pgCancelRequest:
			// It names no database. It carries the key of one session, which
			// only the client that opened the session was given, and it can do
			// nothing but stop that session's query.
			if err := forward(packet); err != nil {
				return sent, true, err
			}
			_, _ = io.Copy(client, upstream)
			return sent, true, nil
		case code>>16 == 3:
			if err := checkStartup(packet[8:], route); err != nil {
				return sent, true, err
			}
			err := forward(packet)
			return sent, false, err
		default:
			return sent, true, &refusedDatabase{reason: "The connection opened with a request PostgreSQL does not have, so which database it wants cannot be known."}
		}
	}
	return sent, true, &refusedDatabase{reason: "The connection asked for encryption again and again and never started."}
}

// ---------------------------------------------------------------------------
// The startup message, when there is no TLS
// ---------------------------------------------------------------------------

// Only a complete routing option identifies a destination. Text in an
// application setting does not tell the server which endpoint to use.
func checkStartup(parameters []byte, route provider.DatabaseRoute) error {
	var named []string
	seenOptions := false
	for {
		key, rest, ok := bytes.Cut(parameters, []byte{0})
		if !ok {
			return &refusedDatabase{reason: "The startup message is cut off, so which database it wants cannot be known."}
		}
		if len(key) == 0 {
			if len(rest) != 0 {
				return &refusedDatabase{reason: "The startup message has trailing data, so which database it wants cannot be known."}
			}
			break
		}
		value, rest, ok := bytes.Cut(rest, []byte{0})
		if !ok {
			return &refusedDatabase{reason: "The startup message is cut off, so which database it wants cannot be known."}
		}
		if strings.EqualFold(string(key), "options") {
			if route.Shared && (seenOptions || string(key) != "options" || !plainOptions(value)) {
				return unnamedDatabase(route)
			}
			seenOptions = true
			for _, field := range strings.Fields(string(value)) {
				k, v, ok := strings.Cut(strings.Replace(field, "%3D", "=", 1), "=")
				if !ok {
					continue
				}
				switch k {
				case "endpoint", "project":
					named = append(named, v)
				case "reference":
					if route.Shared {
						return unnamedDatabase(route)
					}
					named = append(named, v)
				}
			}
		}
		parameters = rest
	}
	for _, name := range named {
		if name != endpointOf(route.ServerName) && name != endpointOf(route.ServerName)+"-pooler" {
			// Startup options can contain a complete login. Only the
			// configured host may reach a record or an error.
			return &refusedDatabase{reason: fmt.Sprintf("The startup options do not select this environment's copy, %q.", route.ServerName)}
		}
	}
	if route.Shared && len(named) != 1 {
		// Two that agree are refused as well. A provider that ignores both
		// falls back to an endpoint written into the password, which is sent
		// later and could be another one.
		return unnamedDatabase(route)
	}
	return nil
}

// plainOptions is false for options that this reader and the server could split
// in two ways. A backslash hides a space from PostgreSQL, and what counts as a
// space beyond ASCII differs between readers.
func plainOptions(value []byte) bool {
	for _, c := range value {
		if c < ' ' || c > '~' || c == '\\' {
			return false
		}
	}
	return true
}

// endpointOf is the part of a name that says which database it is: the first
// label, without the ending that asks for the pooled address of the same one.
func endpointOf(name string) string {
	first, _, _ := strings.Cut(strings.ToLower(name), ".")
	return strings.TrimSuffix(first, "-pooler")
}

func unnamedDatabase(route provider.DatabaseRoute) error {
	return &refusedDatabase{reason: fmt.Sprintf(
		"The database provider answers for many databases at this address, and the connection did not say that it "+
			"wants this environment's copy, %q. Connect by that host name over TLS with a client that sends the "+
			"server name. With libpq, enable sslsni=1.", route.ServerName)}
}

// ---------------------------------------------------------------------------
// The ClientHello, when there is TLS
// ---------------------------------------------------------------------------

const (
	tlsChangeCipherSpec = 0x14
	tlsAlert            = 0x15

	tlsServerNameExtension     = 0
	tlsEncryptedHelloExtension = 0xfe0d
)

// openTLS checks the server name of a handshake and passes the handshake on.
// first is what was already read of the first record.
func openTLS(client, upstream net.Conn, first []byte, route provider.DatabaseRoute, forward func([]byte) error) (err error) {
	defer func() {
		var refused *refusedDatabase
		if errors.As(err, &refused) {
			refused.secure = true
		}
	}()
	hello, err := readHello(io.MultiReader(bytes.NewReader(first), client), route)
	if err != nil {
		return err
	}
	if err := forward(hello); err != nil {
		return err
	}
	// The server may ask for a second hello, and the second one is what it
	// then acts on. So its first answer is read, and a second hello is held to
	// the same rule as the first.
	// A record boundary can fall anywhere in the ServerHello, including
	// inside the random value that distinguishes a retry.
	var prefix []byte
	for len(prefix) < 38 {
		kind, record, err := readRecord(upstream)
		if err != nil {
			return passed(client, record, err)
		}
		if _, err := client.Write(record); err != nil {
			return err
		}
		if kind != tlsHandshake {
			return nil
		}
		prefix = append(prefix, record[5:]...)
		if prefix[0] != 2 {
			return nil
		}
	}
	if !asksForAnotherHello(prefix) {
		return nil
	}
	for {
		kind, record, err := readRecordHeader(client)
		if err != nil {
			return err
		}
		if kind == tlsHandshake {
			hello, err := readHello(io.MultiReader(bytes.NewReader(record), client), route)
			if err != nil {
				return err
			}
			return forward(hello)
		}
		if kind != tlsChangeCipherSpec && kind != tlsAlert {
			return &refusedDatabase{reason: "The TLS handshake went on without the second hello the server asked for, so which database it wants cannot be known."}
		}
		body := make([]byte, binary.BigEndian.Uint16(record[3:5]))
		if _, err := io.ReadFull(client, body); err != nil {
			return err
		}
		if err := forward(append(record, body...)); err != nil {
			return err
		}
	}
}

// passed hands on what a server sent before it stopped, so that its own words
// reach the client even when they are not TLS.
func passed(client io.Writer, sent []byte, err error) error {
	if len(sent) > 0 {
		_, _ = client.Write(sent)
	}
	return err
}

func readRecordHeader(r io.Reader) (byte, []byte, error) {
	head := make([]byte, 5)
	n, err := io.ReadFull(r, head)
	if err != nil {
		return 0, head[:n], err
	}
	if size := binary.BigEndian.Uint16(head[3:5]); head[1] != 3 || size == 0 || size > 1<<14+256 {
		return 0, head, errors.New("not a TLS record")
	}
	return head[0], head, nil
}

func readRecord(r io.Reader) (byte, []byte, error) {
	kind, head, err := readRecordHeader(r)
	if err != nil {
		return 0, head, err
	}
	record := append(head, make([]byte, binary.BigEndian.Uint16(head[3:5]))...)
	n, err := io.ReadFull(r, record[5:])
	return kind, record[:5+n], err
}

// helloRetryRandom is the value that marks a ServerHello as a request for
// another ClientHello. RFC 8446, section 4.1.3.
var helloRetryRandom = []byte{
	0xCF, 0x21, 0xAD, 0x74, 0xE5, 0x9A, 0x61, 0x11, 0xBE, 0x1D, 0x8C, 0x02, 0x1E, 0x65, 0xB8, 0x91,
	0xC2, 0xA2, 0x11, 0x16, 0x7A, 0xBB, 0x8C, 0x5E, 0x07, 0x9E, 0x09, 0xE2, 0xC8, 0xA8, 0x33, 0x9C,
}

func asksForAnotherHello(message []byte) bool {
	// Type, three bytes of length, two of version, and then the random.
	return len(message) >= 38 && message[0] == 2 && bytes.Equal(message[6:38], helloRetryRandom)
}

// readHello reads one whole ClientHello, across as many records as it takes,
// and returns those records unchanged when it asks for this route's database.
func readHello(r io.Reader, route provider.DatabaseRoute) ([]byte, error) {
	unreadable := &refusedDatabase{reason: "The TLS handshake could not be read, so which database the connection wants cannot be known."}
	var raw, message []byte
	want := 4
	for len(message) < want {
		kind, record, err := readRecord(r)
		if err != nil {
			var network net.Error
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &network) {
				return nil, err
			}
			return nil, unreadable
		}
		if kind != tlsHandshake {
			return nil, unreadable
		}
		raw, message = append(raw, record...), append(message, record[5:]...)
		if message[0] != 1 {
			return nil, unreadable
		}
		if len(message) >= 4 {
			want = 4 + int(message[1])<<16 + int(message[2])<<8 + int(message[3])
		}
		if want > tlsMaxHello || len(raw) > 2*tlsMaxHello {
			return nil, unreadable
		}
	}
	name, ok := helloServerName(message[4:])
	if !ok {
		return nil, unreadable
	}
	if name == "" {
		if route.Shared {
			return nil, unnamedDatabase(route)
		}
		return raw, nil
	}
	if !sameServer(name, route) {
		return nil, &refusedDatabase{reason: fmt.Sprintf("The TLS server name does not match this environment's copy, %q.", route.ServerName)}
	}
	return raw, nil
}

func sameServer(name string, route provider.DatabaseRoute) bool {
	name = strings.ToLower(strings.TrimSuffix(name, "."))
	want := strings.ToLower(strings.TrimSuffix(route.ServerName, "."))
	if name == want {
		return true
	}
	if !route.Shared {
		return false
	}
	// The direct and the pooled address of one database.
	_, domain, _ := strings.Cut(name, ".")
	_, wantDomain, _ := strings.Cut(want, ".")
	return domain == wantDomain && endpointOf(name) == endpointOf(want)
}

// helloServerName reads the one server name of a ClientHello. It is stricter
// than a server has to be: anything two readers could understand in two ways
// is not ok, because the server behind this relay is the second reader. An
// encrypted hello is not ok either, since the name in the clear is then not
// the one that counts.
func helloServerName(b []byte) (string, bool) {
	take := func(prefix int) ([]byte, bool) {
		if len(b) < prefix {
			return nil, false
		}
		size := 0
		for _, v := range b[:prefix] {
			size = size<<8 | int(v)
		}
		if len(b) < prefix+size {
			return nil, false
		}
		field := b[prefix : prefix+size]
		b = b[prefix+size:]
		return field, true
	}
	if len(b) < 34 {
		return "", false
	}
	b = b[34:]                              // Version and random.
	for _, prefix := range []int{1, 2, 1} { // Session, ciphers, compression.
		if _, ok := take(prefix); !ok {
			return "", false
		}
	}
	if len(b) == 0 {
		return "", true
	}
	extensions, ok := take(2)
	if !ok || len(b) != 0 {
		return "", false
	}
	name, seen := "", false
	b = extensions
	for len(b) > 0 {
		if len(b) < 2 {
			return "", false
		}
		kind := binary.BigEndian.Uint16(b)
		b = b[2:]
		body, ok := take(2)
		if !ok || kind == tlsEncryptedHelloExtension {
			return "", false
		}
		if kind != tlsServerNameExtension {
			continue
		}
		// One list with one host name in it: length, type 0, length, name.
		if seen || len(body) < 6 || int(binary.BigEndian.Uint16(body)) != len(body)-2 ||
			body[2] != 0 || int(binary.BigEndian.Uint16(body[3:])) != len(body)-5 {
			return "", false
		}
		name, seen = string(body[5:]), true
	}
	return name, true
}

// refuseDatabase tells the client that the relay said no, in the form the
// client can read at that point of the opening.
func refuseDatabase(client net.Conn, refused *refusedDatabase) {
	if refused.secure {
		// A fatal alert, unrecognized_name.
		_, _ = client.Write([]byte{tlsAlert, 3, 3, 0, 2, 2, 112})
		return
	}
	var fields bytes.Buffer
	for _, field := range []string{"SFATAL", "VFATAL", "C08004", "M" + "antifailure: " + refused.reason} {
		fields.WriteString(field)
		fields.WriteByte(0)
	}
	fields.WriteByte(0)
	message := binary.BigEndian.AppendUint32([]byte{'E'}, uint32(fields.Len()+4)) //nolint:gosec // a short sentence
	_, _ = client.Write(append(message, fields.Bytes()...))
}

func upstreamPort(route provider.DatabaseRoute) (string, int) {
	host, port, _ := net.SplitHostPort(route.Upstream)
	number, _ := strconv.Atoi(port)
	return host, number
}
