package env

import (
	"errors"
	"maps"
	"regexp"
	"strings"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// shareLog is the part of a program's output that may go into a report, an event or an
// error. When that is not all of it, a person at their own terminal reads the whole
// there, once. The log of a CI run is for everybody who can read the project.
func (o *Orchestrator) shareLog(output string) string {
	whole := o.hide(redact.PlainText(output))
	if strings.Contains(whole, "invalid input syntax for type ") || strings.Contains(whole, `value "`) || strings.Contains(whole, " is out of range for type ") {
		return report.MigrationLog(whole)
	}
	shared := redact.Log(whole)
	if shared != whole && !InCI(o.getenv) {
		if _, again := o.shown.LoadOrStore(whole, true); !again {
			o.progress(whole)
		}
	}
	return shared
}

// shareStart is shareLog for what a runtime says about a start, whichever runtime it is.
func (o *Orchestrator) shareStart(env provider.Env, err error) (provider.Env, error) {
	said := ""
	var coded *aferrors.Error
	if errors.As(err, &coded) && coded.Code() == aferrors.AFRUN005 {
		said = err.Error()
		clean := *coded
		clean.Fields = maps.Clone(coded.Fields)
		if program := clean.Fields["program"]; program != "" {
			clean.Fields["program"] = o.hide(program)
		}
		// See conflicting errors before the first row value cuts off the log.
		code := o.hide(redact.PlainText(coded.Fields["code"]))
		clean.Fields["code"] = code
		if len(report.MigrationSentences(code)) == 0 || !strings.HasSuffix(coded.Fields["service"], " migration") {
			clean.Fields["code"] = o.shareLog(code)
		}
		err = safeMigrationStart(&clean, coded.Fields["code"])
		// Shorten last, once every private value is out of the log.
		if errors.As(err, &coded) {
			if status, log, ok := strings.Cut(coded.Fields["code"], "\n"); ok {
				coded.Fields["code"] = status + "\n" + startExcerpt(log)
			}
		}
	}
	for i := range env.Services {
		if s := &env.Services[i]; said != "" && s.Detail == said {
			s.Detail = err.Error()
		} else {
			s.Detail = startExcerpt(o.shareLog(s.Detail))
		}
	}
	if err == nil {
		err = o.missingCheckout(env.Services)
	}
	return env, err
}

var databaseCause = regexp.MustCompile(`(?i)(?:\b(?:psycopg[23]?|sqlalchemy\.exc|asyncpg|pg|sqlite3|pymysql)[.:][\w.:]+:|\bSQLSTATE\b|\b(?:relation|column|table|type|schema) .+ does not exist|duplicate key value|violates .+ constraint|\bERROR:\s)`)

var traceCause = regexp.MustCompile(`(?i)\b(?:[\w.]*?(?:error|exception)\b(?: \[[^\]]+\])?(?::|\)|$)|caused by:|traceback \(most recent call last\)|fatal:|panic:)|: (?:command )?not found\s*$`)

// Select lines only after sharing rules have seen the entire log.
// Cutting out a DETAIL line first could expose the rest of a private row.
func startExcerpt(log string) string {
	const limit = 12
	lines := strings.Split(strings.TrimRight(log, "\n"), "\n")
	if len(lines) <= limit {
		return log
	}
	tail := len(lines) - limit
	// The first database error explains later transaction failures.
	for i, line := range lines[:tail] {
		if databaseCause.MatchString(line) && !strings.Contains(strings.ToLower(line), "transaction is aborted") {
			return excerptAt(lines, i, tail)
		}
	}
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if strings.HasPrefix(line, "at ") || strings.HasPrefix(line, "from ") || !traceCause.MatchString(line) {
			continue
		}
		if i < tail {
			return excerptAt(lines, i, tail)
		}
		break
	}
	return strings.Join(lines[tail:], "\n")
}

func excerptAt(lines []string, i, tail int) string {
	head := []string{lines[i], lines[i+1], "..."}
	return strings.Join(append(head, lines[tail+len(head):]...), "\n")
}
