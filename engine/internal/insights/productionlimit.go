package insights

import (
	"fmt"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/internal/verify"
)

// The time limit of production, and the statements that would run into it.
//
// THE FAILURE. A statement that took a minute passed on the copy, because a copy has no
// statement_timeout. Production stopped it after fifteen seconds, in the middle of a deploy.

// closeToLimit is the part of the limit from which a statement counts as close. A short
// lock keeps the same half in reserve (gate.shortLock): the copy has the server to itself,
// and in production the statement shares it with everybody else.
const closeToLimit = 0.5

// ownLimit says whose limit a statement ran with.
type ownLimit int

const (
	limitOfProduction ownLimit = iota
	limitOfMigration
	limitUnknown
)

// running notes it for the statement that is about to run, from what the migration has set.
func (l *migrationLimits) running() {
	if l == nil {
		return
	}
	l.ran = limitOfProduction
	switch v := l.statement.effective(); {
	case v.state == timeoutUnreadable:
		l.ran = limitUnknown
	case v.written:
		l.ran = limitOfMigration
	}
}

// LimitScope is for whom a limit was read.
type LimitScope string

const (
	// LimitForAll is a limit of the server or the database.
	LimitForAll LimitScope = "all"
	// LimitForReader belongs to the login of the refresh alone.
	LimitForReader LimitScope = "reader"
	// LimitForOthers is for every login without its own, and the one of the refresh has one.
	LimitForOthers LimitScope = "others"
)

// SlowStatement is a statement that took longer than production allows, or nearly as long.
type SlowStatement struct {
	Migration string     `json:"migration,omitempty"`
	Index     int        `json:"index,omitempty"`
	SQL       string     `json:"sql"`
	MS        float64    `json:"ms"`
	LimitMS   int64      `json:"limit_ms"`
	Scope     LimitScope `json:"scope"`
	Source    string     `json:"source,omitempty"`
	// SomeLonger says whether some logins have a longer limit, and nil that nobody knows.
	SomeLonger *bool `json:"some_logins_longer,omitempty"`
	// Over is false for a statement that is only close.
	Over bool `json:"over"`
	// Unread means that the migration may set a limit of its own that nobody could read.
	Unread bool `json:"unread,omitempty"`
}

// Certain reports whether the limit holds for the migration as far as anybody can know.
// A login with a longer limit is often the one that deploys, so then it does not.
func (s SlowStatement) Certain() bool { return s.Over && s.holds() }

func (s SlowStatement) holds() bool {
	return s.Scope == LimitForAll && !s.Unread && s.SomeLonger != nil && !*s.SomeLonger
}

// strictest is the limit to compare with. Nobody knows which login migrates production, so
// a stricter one that the login of the refresh does not get counts too.
func strictest(l verify.TimeLimit) (int64, LimitScope) {
	switch l.Source {
	case "database", "global", "configuration file", "command line", "environment variable", "default":
		return l.MS, LimitForAll
	}
	if o := l.OthersMS; o != nil && *o > 0 && (l.MS <= 0 || *o < l.MS) {
		return *o, LimitForOthers
	}
	return l.MS, LimitForReader
}

// compareLimits puts each measured time beside the limit of production. A copy without a
// recorded limit says nothing, like every copy from before this was read.
func (r *Rehearsal) compareLimits(l *verify.ProductionLimits) {
	if r == nil || l == nil {
		return
	}
	limit, scope := strictest(l.Statement)
	if limit <= 0 {
		return
	}
	untimed := r.TotalMS
	for _, st := range r.Statements {
		untimed -= st.MS
		if st.limit == limitOfMigration || st.MS < closeToLimit*float64(limit) {
			continue
		}
		sql := st.AdviceSQL()
		if n := len(st.CommandStatements()); n > 1 {
			// The server times each one and names only the text they came in.
			sql = fmt.Sprintf("one of %d statements that were sent together, and the first is %s", n, sql)
		}
		r.Slow = append(r.Slow, SlowStatement{
			Migration: st.Migration, Index: st.Index, SQL: sql, MS: st.MS,
			LimitMS: limit, Scope: scope, Source: l.Statement.Source, SomeLonger: l.Statement.SomeLonger,
			Over: st.MS >= float64(limit), Unread: st.limit == limitUnknown,
		})
	}
	if r.External && untimed >= float64(limit) {
		r.Missing = append(r.Missing, fmt.Sprintf(
			"production stops a statement after %s, and only schema changes could be timed one by one. "+
				"The migration command spent %s on everything else, so a slow change of rows can be in there",
			limitWords(limit), duration(untimed)))
	}
}

// limitWords is a limit the way somebody sets it, 15s and not 15.0s.
func limitWords(ms int64) string {
	if ms >= 1000 && ms < 60000 && ms%1000 == 0 {
		return fmt.Sprintf("%ds", ms/1000)
	}
	return duration(float64(ms))
}

// Title is the finding in one sentence. It quotes nothing from the migration.
func (s SlowStatement) Title() string {
	stops := "stops a statement"
	if !s.holds() {
		stops = "can stop a statement"
	}
	if s.Over {
		return fmt.Sprintf("A migration is too slow for production: one statement took %s, and production %s after %s.",
			duration(s.MS), stops, limitWords(s.LimitMS))
	}
	return fmt.Sprintf("A migration comes close to a limit of production: one statement took %s, and production %s after %s.",
		duration(s.MS), stops, limitWords(s.LimitMS))
}

// Detail names the statement and says how sure the limit is.
func (s SlowStatement) Detail() string {
	var b strings.Builder
	if s.Migration != "" {
		fmt.Fprintf(&b, "%s, statement %d: ", s.Migration, s.Index)
	}
	b.WriteString(strings.TrimSuffix(s.SQL, ".") + ".")
	if !s.Over {
		b.WriteString(" This was measured on the safe database copy, where nothing else runs. Production is busier, " +
			"so the same statement can take longer there.")
	}
	switch s.Scope {
	case LimitForReader:
		b.WriteString(" This statement_timeout belongs to the login that Antifailure copies production with. " +
			"If your deploy migrates with another login, it may not count there.")
	case LimitForOthers:
		b.WriteString(" This statement_timeout counts for every login that has none of its own. The login that " +
			"Antifailure copies production with has one. If your deploy migrates with that login, this limit does not count.")
	default:
		where := "in the settings of the server"
		switch s.Source {
		case "database":
			where = "on the database"
		case "global":
			where = "for every login"
		}
		b.WriteString(" This statement_timeout is set " + where + ". ")
		switch {
		case s.SomeLonger == nil:
			b.WriteString("Antifailure could not read whether some logins have a longer limit of their own. " +
				"If your deploy uses one of them, this does not count.")
		case *s.SomeLonger:
			b.WriteString("Some logins in production have a longer limit of their own. " +
				"If your deploy uses one of them, this does not count.")
		default:
			b.WriteString("When Antifailure copied production, it found no login with a longer limit of its own.")
		}
	}
	b.WriteString(" If your migration tool sets a limit when it connects, the test may not see it: " +
		"put SET statement_timeout into the migration.")
	if s.Unread {
		b.WriteString(" The migration may also set a limit of its own, and that could not be read from the file.")
	}
	return b.String()
}

// Fix is what to do about it.
func (s SlowStatement) Fix() string {
	return "Do the work in smaller steps, each in a transaction of its own. If one statement has to run this long, " +
		"set a longer statement_timeout in the migration, right before it."
}

// SlowText is the part of af insights about them.
func SlowText(all []SlowStatement) string {
	var b strings.Builder
	for _, s := range all {
		fmt.Fprintf(&b, "%s\n  %s\n  Instead: %s\n\n", s.Title(), coverage.Flatten(s.Detail()), s.Fix())
	}
	return b.String()
}
