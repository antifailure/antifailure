package env

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/antifailure/antifailure/engine/internal/db/pgcopy"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

const sessionsStay = "real people's sessions could not be removed from the copy of the database"

// emptySessionsAt is replaced by the tests whose database is not a real one.
var emptySessionsAt = func(ctx context.Context, url string, named []string) (personas.EmptiedSessions, error) {
	var done personas.EmptiedSessions
	// A new branch of a hosted provider can restart once after it says it is ready.
	err := pgcopy.RetryRead(ctx, pgcopy.ConnectPolicy{}, func(ctx context.Context) error {
		conn, err := pgx.Connect(ctx, url)
		if err != nil {
			return err
		}
		defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
		done, err = personas.EmptySessions(ctx, conn, named)
		return err
	})
	return done, err
}

// emptySessions removes real people's sessions from a branch the provider has just
// made. It does not ask what the personas are: the rows are there because the data
// was copied. It runs on the branch and not on the golden, so that a golden made
// before this existed, or pulled from a store, is covered as well.
//
// last is set where no later call follows, and there a name in auth.sessions that
// has no table is said. Before the migrations it can be a table they make. It returns
// the tables it emptied, and a later call is given them so that it only says new ones.
func (o *Orchestrator) emptySessions(
	ctx context.Context, s *session, b provider.Branch, last bool, before ...string,
) ([]string, error) {
	refuse := func(why string) ([]string, error) {
		return nil, aferrors.Coded(aferrors.AFDB052, "reason", o.opts.Redactor.String(why))
	}
	url, err := s.dbProv.ConnString(ctx, b, provider.ConnDirect)
	if err != nil {
		return refuse(err.Error())
	}
	o.opts.Redactor.Register(url.Reveal())
	// The provider made this branch, and that is the proof that it is a copy. This is
	// the second one, for a provider that is wrong about it.
	if source, err := o.sourceURL(ctx); err == nil && !source.IsZero() && samePlace(source.Reveal(), url.Reveal()) {
		return refuse("the copy has the same address as the database it was copied from, so nothing in it was touched")
	}

	var named []string
	if a := o.opts.Manifest.Auth; a != nil {
		named = a.Sessions
	}
	done, err := emptySessionsAt(ctx, url.Reveal(), named)
	if err != nil {
		return refuse(err.Error())
	}
	if fresh := slices.DeleteFunc(slices.Clone(done.Tables), func(t string) bool { return slices.Contains(before, t) }); len(fresh) > 0 {
		o.progress("emptied " + strings.Join(fresh, ", ") + ", so nobody real is signed in to the copy")
	}
	for _, table := range done.Also {
		o.progress(table + " refers to those sessions, and its rows changed as its foreign key says")
	}
	if last {
		if len(done.Unknown) > 0 {
			o.progress(fmt.Sprintf("%s may hold real people's sessions, and Antifailure does not know. Nothing in there was touched. "+
				"If so, add this to antifailure.yaml under auth: sessions: [%s]",
				strings.Join(done.Unknown, ", "), strings.Join(append(slices.Clone(named), done.Unknown...), ", ")))
		}
		for _, name := range done.Missing {
			o.progress(fmt.Sprintf("auth.sessions names %s, and the database has no table called that, so nothing was emptied for it", name))
		}
	}
	return done.Tables, nil
}

// samePlace reports whether two connection strings lead to one database.
func samePlace(a, b string) bool {
	x, errX := pgx.ParseConfig(a)
	y, errY := pgx.ParseConfig(b)
	if errX != nil || errY != nil {
		return false
	}
	host := func(h string) string {
		h = strings.ToLower(strings.TrimSuffix(h, "."))
		if ip := net.ParseIP(h); h == "localhost" || (ip != nil && ip.IsLoopback()) {
			return "this machine"
		}
		return h
	}
	return host(x.Host) == host(y.Host) && x.Port == y.Port && x.Database == y.Database
}
