package choicecopy

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// Postgres wraps a single-client synthetic service on a disposable local
// cluster. Prepare a small, idle af_choice_seed database and grant the local
// test role CREATEDB. Destroy the cluster after the job, including on abort.
// Serve must finish all writes synchronously using only the supplied connection.
// Snapshot reads deterministic bytes covering the tested state on a separate
// connection. Check compares them with the approved choice, not the request.
type Postgres struct {
	Admin    *pgx.ConnConfig
	Serve    func(http.ResponseWriter, *http.Request, *pgx.Conn)
	Snapshot func(context.Context, *pgx.Conn) ([]byte, error)
	Check    func(Choice, []byte) (bool, error)
}

// Docker services see the selected branch as db:5432, not host loopback.
// Only admit the local runtime's injected URL with the admin database changed.
func localAdmin(cfg *pgx.ConnConfig) bool {
	if cfg == nil || cfg.Database != "postgres" || len(cfg.Fallbacks) != 0 {
		return false
	}
	if cfg.Host == "127.0.0.1" {
		return true
	}
	raw := os.Getenv("DATABASE_URL")
	if cfg.Host != "db" || cfg.Port != 5432 || raw == "" || cfg.ConnString() != raw ||
		os.Getenv("ANTIFAILURE") != "1" || os.Getenv("AF_ENV_ID") == "" ||
		os.Getenv("AF_CHOICE_COPIES") != "postgres-v1" {
		return false
	}
	branch, err := pgx.ParseConfig(raw)
	return err == nil && branch.Host == cfg.Host && branch.Port == cfg.Port &&
		branch.Database == "antifailure" && branch.User == "antifailure" &&
		branch.User == cfg.User && branch.Password == cfg.Password && len(branch.Fallbacks) == 0
}

// Handler accepts only choice traffic. Missing wiring never falls back to a
// shared database. Use one handler per job and AF_CHOICE_COPIES=postgres-v1.
func (p Postgres) Handler() http.Handler {
	if !localAdmin(p.Admin) || p.Serve == nil || p.Check == nil || p.Snapshot == nil {
		return http.NotFoundHandler()
	}
	p.Admin = p.Admin.Copy()
	var mu sync.Mutex
	var active Choice
	var database string
	var observed, broken bool
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		ctx := r.Context()
		id := r.Header.Get("AF-Choice-Copy")
		open := r.URL.Path == prefix+"open"
		if !open && r.URL.Path != prefix+"seal" {
			if database == "" || broken {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			conn, err := p.connect(ctx, database)
			if err != nil {
				broken = true
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			defer func() { _ = conn.Close(ctx) }()
			broken = true
			p.Serve(w, r, conn)
			broken = conn.IsClosed() || conn.PgConn().TxStatus() != 'I'
			observed = true
			return
		}
		if r.Method != http.MethodPost || !copyID.MatchString(id) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if open {
			label := r.Header.Get("AF-Choice-Label")
			if database != "" || !labelDigest.MatchString(label) {
				w.WriteHeader(http.StatusConflict)
				return
			}
			name := "af_choice_" + rand.Text()
			if err := p.exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()+" TEMPLATE af_choice_seed"); err != nil {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			database = name
			active = Choice{id: id, digest: label}
			observed, broken = false, false
		} else if active.id != id {
			w.WriteHeader(http.StatusConflict)
			return
		}
		state, err := p.read(ctx, database)
		effect := "required"
		if !open || err != nil {
			cleanup, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			dropErr := p.exec(cleanup, "DROP DATABASE "+pgx.Identifier{database}.Sanitize())
			database = ""
			choice := active
			active = Choice{}
			if err != nil || dropErr != nil || !observed || broken {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			ok, err := p.Check(choice, state)
			if err != nil {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			effect = "mismatch"
			if ok {
				effect = "match"
			}
		}
		w.Header().Set("AF-Choice-Copy", id)
		w.Header().Set("AF-Choice-Store", "postgres-v1")
		w.Header().Set("AF-Choice-Effect", effect)
		w.Header().Set("AF-Choice-Digest", fmt.Sprintf("%x", sha256.Sum256(state)))
		w.WriteHeader(http.StatusNoContent)
	})
}

func (p Postgres) connect(ctx context.Context, name string) (*pgx.Conn, error) {
	cfg := p.Admin.Copy()
	cfg.Database = name
	return pgx.ConnectConfig(ctx, cfg)
}

func (p Postgres) exec(ctx context.Context, sql string) error {
	conn, err := pgx.ConnectConfig(ctx, p.Admin)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()
	_, err = conn.Exec(ctx, sql)
	return err
}

func (p Postgres) read(ctx context.Context, name string) ([]byte, error) {
	conn, err := p.connect(ctx, name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close(ctx) }()
	return p.Snapshot(ctx, conn)
}
