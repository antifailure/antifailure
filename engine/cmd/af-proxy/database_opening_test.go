package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// startStandInRelay puts the relay in front of the stand in, open for the copy.
func startStandInRelay(t *testing.T, s *sharedPostgres, shared bool) (port string, records func() []record) {
	t.Helper()
	var out bytes.Buffer
	p := databaseTestProxy(&out, s.listener.Addr().String())
	number := databaseTestPort(t)
	relays, err := p.startDatabaseRelays(context.Background(), "127.0.0.1", []provider.DatabaseRoute{{
		Port: number, Upstream: databaseTestUpstream, ServerName: standInCopy + "." + standInDomain, Shared: shared,
	}}, nil)
	require.NoError(t, err)
	t.Cleanup(relays.Close)
	return strconv.Itoa(number), func() []record {
		// Closed first, so that every connection has written its line.
		relays.Close()
		var all []record
		for decoder := json.NewDecoder(bytes.NewReader(out.Bytes())); ; {
			var r record
			if decoder.Decode(&r) != nil {
				return all
			}
			all = append(all, r)
		}
	}
}

func TestDatabaseRelay_NoFormReachesAnotherDatabaseBehindTheAddress(t *testing.T) {
	for _, group := range []struct {
		name      string
		plaintext bool
		forms     []clientForm
	}{{"with TLS", false, hostileForms}, {"without TLS", true, hostilePlainForms}} {
		for _, form := range group.forms {
			t.Run(group.name+"/"+form.name, func(t *testing.T) {
				s := startSharedPostgres(t, group.plaintext)
				// The form works when nothing is in its way, so a refusal
				// below is the relay's and not a mistake in the form.
				_, direct, err := net.SplitHostPort(s.listener.Addr().String())
				require.NoError(t, err)
				reached, err := form.ask(context.Background(), direct, s.roots)
				require.NoError(t, err)
				require.Equal(t, standInProduction, reached)

				port, records := startStandInRelay(t, s, true)
				_, err = form.ask(context.Background(), port, s.roots)
				require.Error(t, err)
				require.Equal(t, []string{standInProduction}, s.databases(), "the relay let the client through")
				lines := records()
				require.Len(t, lines, 1)
				require.False(t, lines[0].Allowed)
				require.Equal(t, "block", lines[0].Mode)
				require.Contains(t, lines[0].Reason, standInCopy)
				// Inside TLS the options and the password cannot be read, so
				// without a server name there is nothing to repeat.
				if group.plaintext && strings.Contains(form.options, standInProduction) {
					require.Equal(t, standInCopy+"."+standInDomain, lines[0].Host)
					require.NotContains(t, lines[0].Reason, standInProduction)
				}
				if form.sni != "" {
					require.NotContains(t, lines[0].Reason, standInProduction)
					require.Equal(t, standInCopy+"."+standInDomain, lines[0].Host)
				}
				require.NotContains(t, lines[0].Reason, standInPassword)
			})
		}
	}
}

func TestDatabaseRelay_TheCopyAnswersEveryOrdinaryForm(t *testing.T) {
	for _, form := range []struct {
		clientForm
		plaintext, shared bool
	}{
		{clientForm{name: "server name", tls: true, sni: standInCopy}, false, true},
		{clientForm{name: "pooled server name", tls: true, sni: standInCopy + "-pooler"}, false, true},
		{clientForm{name: "TLS from the first byte", tls: true, direct: true, sni: standInCopy}, false, true},
		{clientForm{name: "server name and its own option", tls: true, sni: standInCopy, options: "endpoint=" + standInCopy}, false, true},
		{clientForm{name: "own option without TLS", options: "endpoint=" + standInCopy}, true, true},
		{clientForm{name: "setting containing a word like an option", options: "-c app.value=project=alpha endpoint=" + standInCopy}, true, true},
		{clientForm{name: "own option escaped, with a setting", options: "-c my.project=x endpoint%3D" + standInCopy}, true, true},
		{clientForm{name: "server name, address of its own", tls: true, sni: standInCopy}, false, false},
		{clientForm{name: "no server name, address of its own", tls: true, options: "endpoint=" + standInCopy}, false, false},
	} {
		t.Run(form.name, func(t *testing.T) {
			form.password = standInPassword
			s := startSharedPostgres(t, form.plaintext)
			port, records := startStandInRelay(t, s, form.shared)
			reached, err := form.ask(context.Background(), port, s.roots)
			require.NoError(t, err)
			require.Equal(t, standInCopy, reached)
			lines := records()
			require.Len(t, lines, 1)
			require.True(t, lines[0].Allowed)
			require.Positive(t, lines[0].Bytes)
			require.Equal(t, "10.20.30.40", lines[0].Host, "the line names another address than the one reached")
		})
	}
}

// openRaw writes bytes to the relay and returns the connection.
func openRaw(t *testing.T, port string, packets ...[]byte) net.Conn {
	t.Helper()
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", port), time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, conn.SetDeadline(time.Now().Add(5*time.Second)))
	for _, packet := range packets {
		_, err = conn.Write(packet)
		require.NoError(t, err)
	}
	return conn
}

func request(code uint32, rest ...byte) []byte {
	b := binary.BigEndian.AppendUint32(nil, uint32(8+len(rest)))
	return append(binary.BigEndian.AppendUint32(b, code), rest...)
}

func TestDatabaseRelay_DeclinesGSSEncryptionAndStillChecksWhatFollows(t *testing.T) {
	s := startSharedPostgres(t, true)
	port, _ := startStandInRelay(t, s, true)
	conn := openRaw(t, port, request(pgGSSENCRequest))
	answer := make([]byte, 1)
	_, err := io.ReadFull(conn, answer)
	require.NoError(t, err)
	require.Equal(t, "N", string(answer))
	startup, err := (&pgproto3.StartupMessage{ProtocolVersion: 196608, Parameters: map[string]string{
		"user": "owner", "options": "endpoint=" + standInProduction,
	}}).Encode(nil)
	require.NoError(t, err)
	_, err = conn.Write(startup)
	require.NoError(t, err)
	message, err := pgproto3.NewFrontend(conn, conn).Receive()
	require.NoError(t, err)
	refusal, ok := message.(*pgproto3.ErrorResponse)
	require.True(t, ok, "%T", message)
	require.Contains(t, refusal.Message, standInCopy)
	require.NotContains(t, refusal.Message, standInProduction)
	require.Empty(t, s.databases())
}

func TestDatabaseRelay_ACancelRequestArrivesAndCarriesNothingElse(t *testing.T) {
	upstream, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer upstream.Close()
	arrived := make(chan []byte, 1)
	go func() {
		conn, err := upstream.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		// Long enough for more to arrive, if more were passed on.
		_ = conn.SetDeadline(time.Now().Add(500 * time.Millisecond))
		all, _ := io.ReadAll(conn)
		arrived <- all
	}()
	port, _ := startStandInRelay(t, &sharedPostgres{listener: upstream}, true)
	cancel := request(pgCancelRequest, 0, 0, 0, 7, 0, 0, 0, 9)
	conn := openRaw(t, port, cancel, []byte("and more"))
	_, _ = io.Copy(io.Discard, conn)
	require.Equal(t, cancel, <-arrived)
}

func TestDatabaseRelay_LookingAtThePortIsNotARefusal(t *testing.T) {
	s := startSharedPostgres(t, false)
	port, records := startStandInRelay(t, s, true)
	require.NoError(t, openRaw(t, port).Close())
	// The relay has to have seen the connection before it is closed.
	require.Eventually(t, func() bool { accepted, _ := s.counts(); return accepted == 1 }, 5*time.Second, 10*time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	lines := records()
	require.Len(t, lines, 1)
	require.True(t, lines[0].Allowed)
	require.Empty(t, lines[0].Error)
}

func TestDatabaseRelay_BytesThatNameNoDatabaseAreRefused(t *testing.T) {
	hello := captureHello(t, standInCopy+"."+standInDomain)
	for name, packets := range map[string][][]byte{
		"not PostgreSQL":            {[]byte("CONNECT other.example:6432 HTTP/1.1\r\n\r\n")},
		"protocol 2":                {request(2<<16, []byte("user\x00owner\x00\x00")...)},
		"a startup without an end":  {request(3<<16, []byte("options\x00endpoint=x")...)},
		"plain bytes after yes":     {request(pgSSLRequest), []byte("CONNECT other.example:6432\r\n")},
		"a hello with bytes behind": {append(append([]byte{0x16, 3, 1}, binary.BigEndian.AppendUint16(nil, uint16(len(hello)-5+1))...), append(append([]byte(nil), hello[5:]...), 1)...)},
	} {
		t.Run(name, func(t *testing.T) {
			s := startSharedPostgres(t, false)
			port, records := startStandInRelay(t, s, false)
			conn := openRaw(t, port, packets...)
			_, _ = io.Copy(io.Discard, conn)
			lines := records()
			require.Len(t, lines, 1)
			require.False(t, lines[0].Allowed)
			require.Contains(t, lines[0].Reason, "cannot be known")
			require.Empty(t, s.databases())
		})
	}
}

// captureHello returns the first record a real client writes.
func captureHello(t *testing.T, name string) []byte {
	t.Helper()
	client, server := net.Pipe()
	defer server.Close()
	go func() {
		_ = tls.Client(client, &tls.Config{ServerName: name, MinVersion: tls.VersionTLS12}).Handshake()
	}()
	_, record, err := readRecord(server)
	require.NoError(t, err)
	_ = client.Close()
	return record
}

func helloWith(extensions ...[]byte) []byte {
	b := append(make([]byte, 34), 0, 0, 2, 0x13, 1, 1, 0)
	all := bytes.Join(extensions, nil)
	b = append(binary.BigEndian.AppendUint16(b, uint16(len(all))), all...)
	return b
}

func extension(kind uint16, body []byte) []byte {
	b := binary.BigEndian.AppendUint16(nil, kind)
	return append(binary.BigEndian.AppendUint16(b, uint16(len(body))), body...)
}

func serverNames(names ...string) []byte {
	var list []byte
	for _, name := range names {
		list = append(binary.BigEndian.AppendUint16(append(list, 0), uint16(len(name))), name...)
	}
	return append(binary.BigEndian.AppendUint16(nil, uint16(len(list))), list...)
}

func TestHelloServerName_TakesOneNameAndNothingAmbiguous(t *testing.T) {
	one := extension(tlsServerNameExtension, serverNames("copy.test"))
	for name, c := range map[string]struct {
		hello []byte
		want  string
		ok    bool
	}{
		"one name":              {helloWith(extension(10, []byte{0, 0}), one), "copy.test", true},
		"no name":               {helloWith(extension(10, []byte{0, 0})), "", true},
		"no extensions":         {helloWith()[:41], "", true},
		"two names in one list": {helloWith(extension(tlsServerNameExtension, serverNames("copy.test", "other.test"))), "", false},
		"two extensions":        {helloWith(one, extension(tlsServerNameExtension, serverNames("other.test"))), "", false},
		"an encrypted hello":    {helloWith(one, extension(tlsEncryptedHelloExtension, []byte{0})), "", false},
		"bytes at the end":      {append(helloWith(one), 0), "", false},
		"cut off":               {helloWith(one)[:50], "", false},
	} {
		got, ok := helloServerName(c.hello)
		require.Equal(t, c.ok, ok, name)
		if ok {
			require.Equal(t, c.want, got, name)
		}
	}
}

func TestDatabaseRelay_ReadsAHelloSplitOverManyRecords(t *testing.T) {
	split := func(name string) []byte {
		message := captureHello(t, name)[5:]
		var records []byte
		for len(message) > 0 {
			n := min(7, len(message))
			records = append(append(records, 0x16, 3, 1, 0, byte(n)), message[:n]...)
			message = message[n:]
		}
		return records
	}
	route := provider.DatabaseRoute{ServerName: "copy.test", Shared: true}
	want := split("copy.test")
	got, err := readHello(bytes.NewReader(want), route)
	require.NoError(t, err)
	require.Equal(t, want, got, "the records were changed on the way")
	_, err = readHello(bytes.NewReader(split("other.test")), route)
	require.ErrorContains(t, err, "copy.test")
	require.NotContains(t, err.Error(), "other.test")
}

func TestDatabaseRelay_ASecondHelloIsHeldToTheSameName(t *testing.T) {
	for _, split := range []bool{false, true} {
		checkRetry(t, split)
	}
}

func checkRetry(t *testing.T, split bool) {
	copyName := standInCopy + "." + standInDomain
	for second, allowed := range map[string]bool{copyName: true, standInProduction + "." + standInDomain: false} {
		upstream, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		arrived := make(chan []byte, 1)
		first, next := captureHello(t, copyName), captureHello(t, second)
		go func() {
			conn, err := upstream.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			_, _ = io.ReadFull(conn, make([]byte, len(first)))
			retry := append([]byte{2, 0, 0, 36, 3, 3}, helloRetryRandom...)
			retry = append(retry, 0, 0)
			if split {
				_, _ = conn.Write(append([]byte{0x16, 3, 3, 0, 7}, retry[:7]...))
				retry = retry[7:]
			}
			_, _ = conn.Write(append([]byte{0x16, 3, 3, 0, byte(len(retry))}, retry...))
			rest, _ := io.ReadAll(conn)
			arrived <- rest
		}()
		var out bytes.Buffer
		p := databaseTestProxy(&out, upstream.Addr().String())
		number := databaseTestPort(t)
		relays, err := p.startDatabaseRelays(context.Background(), "127.0.0.1", []provider.DatabaseRoute{{Port: number, Upstream: databaseTestUpstream, ServerName: copyName, Shared: true}}, nil)
		require.NoError(t, err)
		conn := openRaw(t, strconv.Itoa(number), first)
		_, _, err = readRecord(conn)
		require.NoError(t, err)
		if split {
			_, _, err = readRecord(conn)
			require.NoError(t, err)
		}
		changeCipher := []byte{0x14, 3, 3, 0, 1, 1}
		_, err = conn.Write(append(append([]byte(nil), changeCipher...), next...))
		require.NoError(t, err)
		require.NoError(t, conn.(*net.TCPConn).CloseWrite())
		rest := <-arrived
		if allowed {
			require.Equal(t, append(changeCipher, next...), rest)
		} else {
			require.Equal(t, changeCipher, rest, "the second hello went through with another name")
		}
		relays.Close()
		_ = upstream.Close()
	}
}

func TestDatabaseRelay_AClientThatNeverSaysAnythingIsLetGo(t *testing.T) {
	before := databaseOpeningTimeout
	databaseOpeningTimeout = 100 * time.Millisecond
	// First, so that it runs last, when the relay no longer reads it.
	t.Cleanup(func() { databaseOpeningTimeout = before })
	s := startSharedPostgres(t, false)
	port, _ := startStandInRelay(t, s, true)
	conn := openRaw(t, port, []byte{0})
	_, err := conn.Read(make([]byte, 1))
	require.ErrorIs(t, err, io.EOF)
}

func TestSameServer(t *testing.T) {
	for _, c := range []struct {
		name         string
		shared, want bool
	}{
		{"ep-one.eu.db.test", false, true},
		{"EP-ONE.eu.db.test.", false, true},
		{"ep-one-pooler.eu.db.test", true, true},
		{"ep-one-pooler.eu.db.test", false, false},
		{"ep-one.us.db.test", true, false},
		{"ep-one-pooler.us.db.test", true, false},
		{"ep-two.eu.db.test", true, false},
		{"ep-one", true, false},
	} {
		route := provider.DatabaseRoute{ServerName: "ep-one.eu.db.test", Shared: c.shared}
		require.Equal(t, c.want, sameServer(c.name, route), "%+v", c)
	}
}

func TestSharedStartupRequiresOneClearDestination(t *testing.T) {
	route := provider.DatabaseRoute{ServerName: "copy.test", Shared: true}
	for name, params := range map[string]string{
		"duplicate":      "options\x00endpoint=copy\x00options\x00-c x.y=z\x00\x00",
		"trailing":       "options\x00endpoint=copy\x00\x00user\x00owner\x00\x00",
		"mixed case":     "OPTIONS\x00endpoint=copy\x00\x00",
		"escaped space":  "options\x00-c x.y=a\\ endpoint=copy\x00\x00",
		"vertical tab":   "options\x00-c x.y=a\vendpoint=copy\x00\x00",
		"next line":      "options\x00-c x.y=a\u0085endpoint=copy\x00\x00",
		"no break space": "options\x00-c x.y=a\u00a0endpoint=copy\x00\x00",
	} {
		t.Run(name, func(t *testing.T) { require.Error(t, checkStartup([]byte(params), route)) })
	}
	require.NoError(t, checkStartup([]byte("options\x00-c x.y=a endpoint=copy\x00\x00"), route))
}

func TestStartupOptionsStayOutOfRecords(t *testing.T) {
	s := startSharedPostgres(t, true)
	port, records := startStandInRelay(t, s, true)
	form := clientForm{options: "endpoint=postgres://alice:private-marker@prod.example/db"}
	_, err := form.ask(context.Background(), port, s.roots)
	require.Error(t, err)
	lines := records()
	require.Len(t, lines, 1)
	require.False(t, lines[0].Allowed)
	raw, err := json.Marshal(lines)
	require.NoError(t, err)
	require.False(t, bytes.Contains(raw, []byte("private-marker")))
	require.True(t, lines[0].Host == standInCopy+"."+standInDomain)
}

func TestTLSNameStaysPrivate(t *testing.T) {
	s := startSharedPostgres(t, false)
	port, records := startStandInRelay(t, s, true)
	_, err := (clientForm{tls: true, sni: "private-token-123"}).ask(t.Context(), port, s.roots)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "private-token")
	lines := records()
	require.Len(t, lines, 1)
	require.False(t, lines[0].Allowed)
	encoded, err := json.Marshal(lines)
	require.NoError(t, err)
	require.False(t, bytes.Contains(encoded, []byte("private-token")))
	require.Equal(t, standInCopy+"."+standInDomain, lines[0].Host)
}

func TestDisabledServerName(t *testing.T) {
	err := unnamedDatabase(provider.DatabaseRoute{ServerName: "copy.example"})
	require.ErrorContains(t, err, "sslsni")
	require.NotContains(t, err.Error(), "every current")
}
