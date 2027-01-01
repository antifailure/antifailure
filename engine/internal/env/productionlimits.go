package env

import (
	"context"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/internal/verify"
)

// limitsQuery asks what this login gets, and where from. reset_val and not setting, because
// a pooler can hand out a session in which somebody else changed the value.
const limitsQuery = `
SELECT name, reset_val, source FROM pg_catalog.pg_settings
WHERE name IN ('statement_timeout', 'lock_timeout')`

// givenQuery asks what is set for everybody, which comes first, and what for each login.
// It names no login. What is set in this database counts before what is set in all of
// them, and a role that cannot log in never gets its own settings. Every login may read
// this table until somebody takes that right away.
const givenQuery = `
SELECT DISTINCT ON (d.setrole, split_part(c, '=', 1))
  d.setrole = 0, split_part(c, '=', 1), split_part(c, '=', 2)
FROM pg_catalog.pg_db_role_setting d
CROSS JOIN LATERAL unnest(d.setconfig) c
LEFT JOIN pg_catalog.pg_roles r ON r.oid = d.setrole
WHERE split_part(c, '=', 1) IN ('statement_timeout', 'lock_timeout')
  AND (d.setrole = 0 OR r.rolcanlogin)
  AND d.setdatabase IN (0, (SELECT oid FROM pg_catalog.pg_database WHERE datname = current_database()))
ORDER BY d.setrole, split_part(c, '=', 1), d.setdatabase DESC`

// productionLimits reads the time limits of production while a copy is made. Nil when there
// is no production or it does not say, and a refresh never fails over it.
func (o *Orchestrator) productionLimits(ctx context.Context, source secrets.Value) *verify.ProductionLimits {
	if source.IsZero() {
		return nil
	}
	l, err := readProductionLimits(ctx, source)
	if err != nil {
		// The error of a driver can quote the address, so it is not repeated.
		o.progress("the time limits of production could not be read, so a migration is not compared with them")
		return nil
	}
	return l
}

func readProductionLimits(ctx context.Context, source secrets.Value) (*verify.ProductionLimits, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cfg, err := pgx.ParseConfig(source.Reveal())
	if err != nil {
		return nil, err
	}
	// A limit in the connection string is about the copying, not about production.
	delete(cfg.RuntimeParams, "statement_timeout")
	delete(cfg.RuntimeParams, "lock_timeout")
	if strings.Contains(cfg.RuntimeParams["options"], "_timeout") {
		delete(cfg.RuntimeParams, "options")
	}
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	rows, err := conn.Query(ctx, limitsQuery, pgx.QueryExecModeSimpleProtocol)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out verify.ProductionLimits
	for rows.Next() {
		var name, value string
		var l verify.TimeLimit
		if err := rows.Scan(&name, &value, &l.Source); err != nil {
			return nil, err
		}
		if l.MS, err = strconv.ParseInt(value, 10, 64); err != nil {
			return nil, err
		}
		if name == "statement_timeout" {
			out.Statement = l
		} else {
			out.Lock = l
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	given, err := givenLimits(ctx, conn)
	if err == nil {
		given.compare("statement_timeout", &out.Statement)
		given.compare("lock_timeout", &out.Lock)
	}
	// Without an answer the two facts stay empty, which means that nobody knows.
	return &out, nil
}

// given is what somebody set for everybody and for single logins, by the name of the limit.
type given struct {
	everybody map[string]string
	logins    map[string][]string
}

func givenLimits(ctx context.Context, conn *pgx.Conn) (given, error) {
	out := given{everybody: map[string]string{}, logins: map[string][]string{}}
	rows, err := conn.Query(ctx, givenQuery, pgx.QueryExecModeSimpleProtocol)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var all bool
		var name, value string
		if err := rows.Scan(&all, &name, &value); err != nil {
			return out, err
		}
		if all {
			out.everybody[name] = value
		} else {
			out.logins[name] = append(out.logins[name], value)
		}
	}
	return out, rows.Err()
}

// compare fills in what the login of the refresh does not see: the limit that its own one
// hides, and whether any login has a longer one than the rest.
func (g given) compare(name string, l *verify.TimeLimit) {
	general := l.MS
	if l.Source == "user" || l.Source == "database user" {
		ms, ok := timeoutMS(g.everybody[name])
		if !ok {
			return
		}
		general, l.OthersMS = ms, &ms
	}
	longer := false
	for _, text := range g.logins[name] {
		ms, ok := timeoutMS(text)
		if !ok {
			return
		}
		longer = longer || general > 0 && (ms == 0 || ms > general)
	}
	l.SomeLonger = &longer
}

// timeoutMS reads a timeout the way Postgres does: a number with an optional unit, and
// milliseconds when there is none.
func timeoutMS(text string) (int64, bool) {
	text = strings.TrimSpace(text)
	unit := strings.TrimLeft(text, "0123456789.")
	n, err := strconv.ParseFloat(strings.TrimSuffix(text, unit), 64)
	if err != nil {
		return 0, false
	}
	each, known := map[string]float64{"": 1, "us": 0.001, "ms": 1, "s": 1000, "min": 60_000, "h": 3_600_000, "d": 86_400_000}[strings.TrimSpace(unit)]
	return int64(math.Round(n * each)), known
}
