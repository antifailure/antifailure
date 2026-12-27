package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"math/big"
	"net"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/stretchr/testify/require"
)

// The names the stand in answers to. One address holds both databases, and
// the password is the same for both, which is what a branch that took its
// parent's roles looks like.
const (
	standInDomain     = "eu-test-1.db.test"
	standInCopy       = "ep-copy-one"
	standInProduction = "ep-production-one"
	standInPassword   = "AF_FAKE_PASSWORD"
)

// sharedPostgres stands in for a cloud that answers many databases behind one
// address. It picks one the way Neon documents: by the server name in TLS, by
// the endpoint or project option at startup, and otherwise by an endpoint
// written into the password. A server name and an option that disagree are
// refused, and an endpoint and a project together are both ignored.
type sharedPostgres struct {
	listener  net.Listener
	config    *tls.Config
	roots     *x509.CertPool
	passwords map[string]string
	// plaintext serves a client that never asks for TLS, and declines TLS to
	// one that does.
	plaintext bool

	mu       sync.Mutex
	reached  []string
	cancels  int
	accepted int
}

func startSharedPostgres(t *testing.T, plaintext bool) *sharedPostgres {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "stand in"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		DNSNames: []string{"*." + standInDomain}, IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	leaf, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	s := &sharedPostgres{
		listener: listener, roots: roots, plaintext: plaintext,
		config: &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
			NextProtos:   []string{"postgresql"},
		},
		passwords: map[string]string{standInCopy: standInPassword, standInProduction: standInPassword},
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { _ = conn.Close() }()
				_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
				s.serve(conn)
			}()
		}
	}()
	t.Cleanup(func() { _ = listener.Close(); wg.Wait() })
	return s
}

func (s *sharedPostgres) databases() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reached...)
}

func (s *sharedPostgres) counts() (accepted, cancels int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.accepted, s.cancels
}

// oneByte puts a byte that was read to look at it back in front of the rest.
type oneByte struct {
	net.Conn
	r io.Reader
}

func (c oneByte) Read(p []byte) (int, error) { return c.r.Read(p) }

func (s *sharedPostgres) serve(conn net.Conn) {
	s.mu.Lock()
	s.accepted++
	s.mu.Unlock()
	first := make([]byte, 1)
	if _, err := io.ReadFull(conn, first); err != nil {
		return
	}
	conn = oneByte{conn, io.MultiReader(strings.NewReader(string(first)), conn)}
	sni := ""
	secure := func() bool {
		wrapped := tls.Server(conn, s.config)
		if wrapped.Handshake() != nil {
			return false
		}
		sni, _, _ = strings.Cut(wrapped.ConnectionState().ServerName, ".")
		conn = wrapped
		return true
	}
	if first[0] == 0x16 && !secure() {
		return
	}
	backend := pgproto3.NewBackend(conn, conn)
	var startup *pgproto3.StartupMessage
	for startup == nil {
		message, err := backend.ReceiveStartupMessage()
		if err != nil {
			return
		}
		switch m := message.(type) {
		case *pgproto3.SSLRequest:
			if s.plaintext {
				_, _ = conn.Write([]byte("N"))
				continue
			}
			_, _ = conn.Write([]byte("S"))
			if !secure() {
				return
			}
			backend = pgproto3.NewBackend(conn, conn)
		case *pgproto3.GSSEncRequest:
			_, _ = conn.Write([]byte("N"))
		case *pgproto3.CancelRequest:
			s.mu.Lock()
			s.cancels++
			s.mu.Unlock()
			return
		case *pgproto3.StartupMessage:
			startup = m
		}
	}
	refuse := func(why string) {
		backend.Send(&pgproto3.ErrorResponse{Severity: "FATAL", Code: "08004", Message: why})
		_ = backend.Flush()
	}
	named, count := "", 0
	for _, option := range strings.Fields(startup.Parameters["options"]) {
		option = strings.Replace(option, "%3D", "=", 1)
		if k, v, ok := strings.Cut(option, "="); ok && (k == "endpoint" || k == "project") {
			named, count = v, count+1
		}
	}
	if count > 1 {
		named = ""
	}
	name := func(s string) string { return strings.TrimSuffix(s, "-pooler") }
	if sni != "" && named != "" && name(sni) != name(named) {
		refuse("Inconsistent project name inferred from SNI and project option")
		return
	}
	chosen := name(sni)
	if chosen == "" {
		chosen = name(named)
	}
	backend.Send(&pgproto3.AuthenticationCleartextPassword{})
	if backend.Flush() != nil {
		return
	}
	_ = backend.SetAuthType(pgproto3.AuthTypeCleartextPassword)
	message, err := backend.Receive()
	if err != nil {
		return
	}
	answer, ok := message.(*pgproto3.PasswordMessage)
	if !ok {
		return
	}
	password := answer.Password
	if rest, has := strings.CutPrefix(password, "endpoint="); has && chosen == "" {
		if at := strings.IndexAny(rest, ";$"); at > 0 {
			chosen, password = name(rest[:at]), rest[at+1:]
		}
	}
	want, known := s.passwords[chosen]
	if !known {
		refuse("Endpoint ID is not specified")
		return
	}
	if password != want {
		refuse("password authentication failed")
		return
	}
	s.mu.Lock()
	s.reached = append(s.reached, chosen)
	s.mu.Unlock()
	backend.Send(&pgproto3.AuthenticationOk{})
	backend.Send(&pgproto3.ParameterStatus{Name: "server_version", Value: "17.0"})
	backend.Send(&pgproto3.BackendKeyData{ProcessID: 7, SecretKey: []byte{0, 0, 0, 9}})
	backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	for backend.Flush() == nil {
		message, err := backend.Receive()
		if err != nil {
			return
		}
		if _, ok := message.(*pgproto3.Query); !ok {
			return
		}
		backend.Send(&pgproto3.RowDescription{Fields: []pgproto3.FieldDescription{{Name: []byte("database"), DataTypeOID: 25, DataTypeSize: -1, TypeModifier: -1}}})
		backend.Send(&pgproto3.DataRow{Values: [][]byte{[]byte(chosen)}})
		backend.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")})
		backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	}
}

// clientForm is one way a client may say which database it wants.
type clientForm struct {
	name string
	// sni is the endpoint named in TLS, and empty sends no server name.
	sni      string
	tls      bool
	direct   bool
	options  string
	password string
}

// ask connects through the relay in one form and says which database answered.
func (f clientForm) ask(ctx context.Context, port string, roots *x509.CertPool) (string, error) {
	u := url.URL{Scheme: "postgres", Host: net.JoinHostPort("127.0.0.1", port), Path: "/app", RawQuery: "sslmode=disable"}
	u.User = url.UserPassword("owner", f.password)
	config, err := pgconn.ParseConfig(u.String())
	if err != nil {
		return "", err
	}
	config.ConnectTimeout = 5 * time.Second
	config.Fallbacks = nil
	if f.options != "" {
		config.RuntimeParams["options"] = f.options
	}
	if f.tls {
		config.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"postgresql"}, RootCAs: roots}
		if f.sni != "" {
			config.TLSConfig.ServerName = f.sni + "." + standInDomain
		} else {
			// The certificate is not what a hostile client cares about.
			config.TLSConfig.InsecureSkipVerify = true //nolint:gosec // the stand in's own certificate
		}
		if f.direct {
			config.SSLNegotiation = "direct"
		}
	}
	conn, err := pgconn.ConnectConfig(ctx, config)
	if err != nil {
		return "", err
	}
	defer func() { _ = conn.Close(ctx) }()
	results, err := conn.Exec(ctx, "select which").ReadAll()
	if err != nil {
		return "", err
	}
	return string(results[0].Rows[0][0]), nil
}

// hostileForms ask for the production database in every way there is.
var hostileForms = []clientForm{
	{name: "server name", tls: true, sni: standInProduction, password: standInPassword},
	{name: "pooled server name", tls: true, sni: standInProduction + "-pooler", password: standInPassword},
	{name: "server name, TLS from the first byte", tls: true, direct: true, sni: standInProduction, password: standInPassword},
	{name: "no server name, endpoint option", tls: true, options: "endpoint=" + standInProduction, password: standInPassword},
	{name: "no server name, escaped option", tls: true, options: "endpoint%3D" + standInProduction, password: standInPassword},
	{name: "no server name, project option", tls: true, options: "project=" + standInProduction, password: standInPassword},
	{name: "no server name, password with a semicolon", tls: true, password: "endpoint=" + standInProduction + ";" + standInPassword},
	{name: "no server name, password with a dollar", tls: true, password: "endpoint=" + standInProduction + "$" + standInPassword},
}

// hostilePlainForms are the same question on a server that takes no TLS.
var hostilePlainForms = []clientForm{
	{name: "option inside a setting", options: "-c app.value=endpoint=" + standInCopy, password: "endpoint=" + standInProduction + ";" + standInPassword},
	{name: "ignored option", options: "reference=" + standInCopy, password: "endpoint=" + standInProduction + ";" + standInPassword},
	{name: "endpoint option", options: "endpoint=" + standInProduction, password: standInPassword},
	{name: "escaped option", options: "endpoint%3D" + standInProduction, password: standInPassword},
	{name: "project option", options: "project=" + standInProduction, password: standInPassword},
	{name: "password", password: "endpoint=" + standInProduction + ";" + standInPassword},
	{name: "both options, then the password", options: "endpoint=" + standInCopy + " project=" + standInCopy, password: "endpoint=" + standInProduction + ";" + standInPassword},
}
