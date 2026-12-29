package env

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// Use the host address of the same direct branch connection that the
// migration container receives on its private network. Never inspect the
// source, a golden, the row count, or a cached result of a previous start.
func emptyDatabaseCheck(direct secrets.Value) func(context.Context, func() error) error {
	return func(ctx context.Context, create func() error) error {
		if direct.IsZero() {
			return tableCheckFailed()
		}
		probe, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		conn, err := pgx.Connect(probe, direct.Reveal())
		if err != nil {
			return tableCheckFailed()
		}
		defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
		return createOnEmpty(probe, conn, create)
	}
}

func tableCheckFailed() error {
	return aferrors.Coded(aferrors.AFRUN040, "detail", "Could not check the tables in the app copy. Skipped table creation.")
}

type catalogReader interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// A session lock lasts until the direct connection closes after create.
// Check the catalog in a separate statement after acquiring it. Even an
// empty table in a different schema rules out first-time setup. A table that
// an extension brought, such as spatial_ref_sys of PostGIS, does not.
func createOnEmpty(ctx context.Context, conn catalogReader, create func() error) error {
	var locked, occupied bool
	if err := conn.QueryRow(ctx, "SELECT pg_catalog.pg_try_advisory_lock(1936028790, 1)").Scan(&locked); err != nil || !locked {
		return tableCheckFailed()
	}
	if err := conn.QueryRow(ctx, `SELECT EXISTS (
 SELECT 1 FROM pg_catalog.pg_class c
 JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
 WHERE c.relkind IN ('r','p','f') AND c.relpersistence <> 't'
 AND n.nspname <> 'information_schema' AND n.nspname NOT LIKE 'pg\_%'
 AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_depend d
 WHERE d.classid='pg_catalog.pg_class'::pg_catalog.regclass AND d.objid=c.oid
 AND d.refclassid='pg_catalog.pg_extension'::pg_catalog.regclass AND d.deptype='e')
 )`).Scan(&occupied); err != nil || ctx.Err() != nil {
		return tableCheckFailed()
	}
	if occupied {
		return nil
	}
	return create()
}
