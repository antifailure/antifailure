package env

import (
	"context"
	"errors"
	"maps"
	"regexp"
	"strings"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
)

var (
	migrationPlace = regexp.MustCompile(`(?:^|[ :"'(])([a-zA-Z0-9_./-]+\.sql(?::[0-9]+| statement [0-9]+)?)(?:$|[ :"'()])`)
	noticeLine     = regexp.MustCompile(`(?i)\b(?:NOTICE|WARNING|HINT|CONTEXT|STATEMENT|DEBUG):|, skipping\b`)
	detailLine     = regexp.MustCompile(`(?i)\bDETAIL\s*:`)
	prismaHeader   = regexp.MustCompile(`^Error: P3018\b`)
	toolNoise      = regexp.MustCompile(`(?i)\b(?:timeout|timed out|connection (?:closed|lost)|fatal:)`)
	errorLine      = regexp.MustCompile(`(?i)\b(?:error|PostgresError|QueryFailedError|IntegrityError|pq):\s*\S`)
	integerSyntax  = regexp.MustCompile(`^invalid input syntax for type (?:smallint|integer|bigint)$`)
	quotedInput    = regexp.MustCompile(`^: "([^"\r\n]+)"`)
)

// The runtime error carries one unprinted bit across repeated sharing.
// A row can imitate words in the log but cannot set an error field.
const numberedCodeField = "numbered_code"

// A shape output has no quotes or newlines. Ignore the tool's suffix, but
// never let stripping controls or secrets manufacture a match before it.
func failedOnCode(raw, plain, sentence string) bool {
	before, rest, _ := strings.Cut(plain, sentence)
	m := quotedInput.FindStringSubmatch(rest)
	return m != nil && masking.NonIntegerCode(m[1]) && strings.HasPrefix(raw, before+sentence+m[0])
}

// Migration tools can print one error several times, wrapped in SQL or a stack trace.
// A later line can contradict the diagnosis but cannot supply it after a row value.
func migrationMessage(log string) (where, message string) {
	// A value may contain a fake DETAIL line and another error.
	if strings.Contains(log, "invalid input syntax for type ") || strings.Contains(log, `value "`) {
		log = report.MigrationLog(log)
	}
	var tail string
	if at := detailLine.FindStringIndex(log); at != nil {
		_, tail, _ = strings.Cut(log[at[0]:], "\n")
		log = log[:at[0]]
	}
	log = report.MigrationLog(log)
	for line := range strings.SplitSeq(log, "\n") {
		if noticeLine.MatchString(line) || prismaHeader.MatchString(strings.TrimSpace(line)) {
			continue
		}
		if i := strings.Index(line, "syntax error"); i >= 0 {
			line = line[:i+len("syntax error")]
		}
		found := report.MigrationSentences(line)
		if len(found) == 0 && errorLine.MatchString(line) && !toolNoise.MatchString(line) {
			return "", ""
		}
		for _, sentence := range found {
			if message != "" && message != sentence {
				return "", ""
			}
			message = sentence
			if m := migrationPlace.FindStringSubmatch(line[:strings.Index(line, sentence)]); m != nil {
				where = m[1]
			}
		}
	}
	if message != "" {
		for line := range strings.SplitSeq(tail, "\n") {
			if noticeLine.MatchString(line) || detailLine.MatchString(line) {
				continue
			}
			for _, later := range report.MigrationSentences(line) {
				if later != message {
					return "", ""
				}
			}
		}
	}
	return where, message
}

// SafeMigrationStart also protects the error shown when the comparison cannot run.
func SafeMigrationStart(err error) error {
	return safeMigrationStart(err, "")
}

func safeMigrationStart(err error, raw string) error {
	var coded *aferrors.Error
	if !errors.As(err, &coded) || coded.Code() != aferrors.AFRUN005 || !strings.HasSuffix(coded.Fields["service"], " migration") {
		return err
	}
	if raw == "" {
		raw = coded.Fields["code"]
	}
	plain := redact.PlainText(coded.Fields["code"])
	status, log, ok := strings.Cut(plain, "\n")
	if !ok {
		return err
	}
	shared := report.MigrationLog(log)
	if at := detailLine.FindStringIndex(shared); at != nil {
		shared = strings.TrimSpace(shared[:at[0]])
	}
	where, message := migrationMessage(log)
	switch {
	case message != "":
		shared = "ERROR: " + message
		if where != "" {
			shared = where + ": " + shared
		}
	case len(report.MigrationSentences(shared)) != 0:
		shared = "The migration log did not identify a single database error."
	case insights.PrintedInterruption(shared) == insights.UnconfirmedResource:
		shared, _ = insights.UnconfirmedResource.Advice()
	}
	clean := *coded
	clean.Fields = maps.Clone(coded.Fields)
	clean.Fields["code"] = status + "\n" + shared
	if integerSyntax.MatchString(message) && failedOnCode(raw, plain, message) {
		clean.Fields[numberedCodeField] = "true"
	}
	// A wrapped cause can repeat the private value. Keep only cancellation.
	clean.Err = nil
	switch {
	case errors.Is(err, context.Canceled):
		clean.Err = context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		clean.Err = context.DeadlineExceeded
	}
	return &clean
}
