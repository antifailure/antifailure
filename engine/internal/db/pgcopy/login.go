package pgcopy

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"errors"
	"net/url"
	"time"

	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// LoginProof opens the copy using exactly the login about to be handed out.
// Save only after a provider reset. The copy can read and write this table,
// but cannot make a valid receipt for another password or another branch.
// Neither the API key nor the database password goes into SQL.
func LoginProof(ctx context.Context, key secrets.Value, branch string, conn secrets.Value, save bool) (bool, error) {
	failed := errors.New("could not verify the login on the database copy. If this happens again, run af down and then af up")
	u, err := url.Parse(conn.Reveal())
	if err != nil || key.IsZero() || branch == "" || u.User == nil {
		return false, failed
	}
	mac := hmac.New(sha256.New, []byte(key.Reveal()))
	mac.Write([]byte("af-copy-login-v1\x00" + branch + "\x00" + u.User.String()))
	tag := mac.Sum(nil)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	db, err := OpenDB(conn)
	if err != nil {
		return false, failed
	}
	defer func() { _ = db.Close() }()
	if save {
		if _, err = db.ExecContext(ctx, `CREATE SCHEMA IF NOT EXISTS _antifailure;
 CREATE TABLE IF NOT EXISTS _antifailure.copy_login (singleton boolean PRIMARY KEY, receipt bytea NOT NULL)`); err != nil {
			return false, failed
		}
		if _, err = db.ExecContext(ctx, `INSERT INTO _antifailure.copy_login VALUES(true,$1)
 ON CONFLICT (singleton) DO UPDATE SET receipt=excluded.receipt`, tag); err != nil {
			return false, failed
		}
	}
	var exists bool
	if err = db.QueryRowContext(ctx, "SELECT pg_catalog.to_regclass('_antifailure.copy_login') IS NOT NULL").Scan(&exists); err != nil {
		return false, failed
	}
	if !exists {
		return false, nil
	}
	var stored []byte
	if err = db.QueryRowContext(ctx, "SELECT receipt FROM _antifailure.copy_login WHERE singleton").Scan(&stored); errors.Is(err, sql.ErrNoRows) {
		// An interrupted save, or an application that emptied every table.
		return false, nil
	} else if err != nil {
		return false, failed
	}
	return hmac.Equal(tag, stored), nil
}
