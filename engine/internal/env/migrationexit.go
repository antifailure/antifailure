package env

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// MigrationExit is the part of the migration log that can be shared.
type MigrationExit struct {
	Service, Where, Message, Fix string
	table, column, constraint    string
	fact                         string
	numberedCode                 bool
}

const (
	integerInput    = "integer syntax"
	otherInput      = "the input format"
	rangeError      = "the numeric range of the target type"
	schemaOnly      = "schema"
	valueLength     = "the length limit"
	numberSize      = "the numeric range"
	notNull         = "NOT NULL"
	uniqueKey       = "uniqueness"
	foreignKey      = "references"
	checkConstraint = "the check constraint"
)

// StoppedInMigration says that a start ended while a migrate command ran.
func StoppedInMigration(err error) bool {
	var coded *aferrors.Error
	return errors.As(err, &coded) && !errors.Is(err, context.Canceled) &&
		strings.HasSuffix(coded.Fields["service"], " migration")
}

// ReadMigrationExit accepts only the runtime's exit for a declared migrate command.
// An application exiting after its migration carries the same error code.
func ReadMigrationExit(m *schema.Manifest, err error) (MigrationExit, string) {
	const unknown = "The start did not show that the project's migration command failed."
	var coded *aferrors.Error
	if !errors.As(err, &coded) || coded.Code() != aferrors.AFRUN005 ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return MigrationExit{}, unknown
	}
	name, ok := strings.CutSuffix(coded.Fields["service"], " migration")
	if !ok || !slices.ContainsFunc(m.Services, func(s schema.Service) bool {
		return s.Name == name && s.Migrate != ""
	}) {
		return MigrationExit{}, unknown
	}
	plain := redact.PlainText(coded.Fields["code"])
	status, log, _ := strings.Cut(plain, "\n")
	code, parseErr := strconv.Atoi(status)
	// 124 and above include timeouts, shell launch failures and signals.
	if parseErr != nil || code < 1 || code >= 124 {
		return MigrationExit{}, "The migration command stopped without a reliable database result."
	}
	const unread = "The database error did not identify the affected columns. Check the failing statement against 'af mask plan'."
	where, sentence := migrationMessage(log)
	if sentence == "" {
		cause, fix := insights.UnconfirmedResource.Advice()
		if log == cause || insights.PrintedInterruption(report.MigrationLog(log)) != "" {
			return MigrationExit{}, cause + " " + fix
		}
		if toolNoise.MatchString(log) {
			return MigrationExit{}, "The migration command stopped without a reliable database result."
		}
		return MigrationExit{}, unread
	}
	f := MigrationExit{Service: name, Where: where, Message: "ERROR: " + sentence}
	parts := strings.Split(sentence, `"`)
	switch {
	case strings.HasPrefix(sentence, "invalid input syntax for type "):
		f.fact = otherInput
		if integerSyntax.MatchString(sentence) {
			f.fact = integerInput
			f.numberedCode = coded.Fields[numberedCodeField] == "true" || failedOnCode(coded.Fields["code"], plain, sentence)
		}
	case strings.HasPrefix(sentence, "value is out of range for type "):
		f.fact = rangeError
	case strings.HasPrefix(sentence, "value too long"):
		f.fact, f.Fix = valueLength, "Check existing lengths before shortening the column. Keep enough room for the longest value."
	case sentence == "numeric field overflow":
		f.fact, f.Fix = numberSize, "Check the range of existing values and increase the numeric precision."
	case strings.HasPrefix(sentence, "null value in column "), strings.HasSuffix(sentence, " contains null values"):
		f.fact, f.column, f.table = notNull, parts[1], parts[3]
	case strings.HasPrefix(f.Message, "ERROR: duplicate key "), strings.HasPrefix(f.Message, "ERROR: could not create unique index "):
		f.fact, f.constraint = uniqueKey, parts[1]
	case strings.HasPrefix(f.Message, "ERROR: insert or update "), strings.HasPrefix(f.Message, "ERROR: update or delete "):
		f.fact, f.table, f.constraint = foreignKey, parts[1], parts[3]
		if len(parts) > 5 {
			f.table = parts[5]
		}
	case strings.HasPrefix(f.Message, "ERROR: new row "):
		f.fact, f.table, f.constraint = checkConstraint, parts[1], parts[3]
	case strings.HasPrefix(f.Message, "ERROR: check constraint "):
		f.fact, f.constraint, f.table = checkConstraint, parts[1], parts[3]
	default:
		f.fact = schemaOnly
		f.Fix = "Check the object names and the order of the schema changes against the base version."
		switch {
		case sentence == "syntax error":
			f.Fix = "Correct the SQL syntax at the reported location and retry the migration."
		case strings.HasPrefix(sentence, "permission denied"):
			f.Fix = "Check the migration role's privileges on this relation."
		case strings.HasPrefix(sentence, "cannot drop"):
			f.Fix = "Move or remove dependent objects before dropping this one."
		case strings.Contains(sentence, " of type "), strings.Contains(sentence, "cannot be cast"):
			f.Fix = "Convert the expression to the column's type before writing it."
		}
	}
	switch f.fact {
	case integerInput, otherInput, rangeError:
		f.Fix = "Find the rows that do not convert. Clean or map them before changing the type."
	case notNull:
		f.Fix = "Fill missing values before setting NOT NULL. Supply the column on every insert."
	case uniqueKey:
		f.Fix = "Resolve duplicate keys before adding the unique index. Check whether the migration inserts a key twice."
	case foreignKey:
		f.Fix = "Create the referenced rows first and update dependent rows before deleting their targets."
	case checkConstraint:
		f.Fix = "Update rows that violate the check before validating it."
	}
	return f, ""
}

// MaskingReason is empty only when every column kept the failed property.
// For a foreign key the referencing and referenced columns alternate.
func (f MigrationExit) MaskingReason(columns []masking.Assignment) string {
	if f.fact == schemaOnly {
		return ""
	}
	if len(columns) == 0 || f.fact == foreignKey && len(columns)%2 != 0 {
		what := f.constraint
		if f.column != "" {
			what = f.table + "." + f.column
		}
		if what == "" {
			return "Could not tie the failing statement to columns of the masked copy. Check its file and line against 'af mask plan'."
		}
		return "Could not match " + what + " to the columns of the masked copy. Check the statement against 'af mask plan'."
	}
	for i, a := range columns {
		column := a.Table.String() + "." + a.Column.Name
		if a.Problem != "" || a.Column.Generated {
			return "Could not verify how masking affected " + column + ". Check its rule in 'af mask plan'."
		}
		if !a.Rewrites() {
			// A parent key can change this column by cascade.
			k := a.KeptFacts()
			if a.Column.Type == "" || k.Smallest && k.Biggest {
				continue
			}
			if !keepsMigrationFact(a, f.fact) || f.fact == foreignKey {
				return "Masking can change " + column + " through its parent key. Check the parent's rule in 'af mask plan'."
			}
			continue
		}
		kept := keepsMigrationFact(a, f.fact)
		if f.fact == foreignKey {
			other := columns[i^1]
			kept = kept && a.Transform == other.Transform && a.Link != "" && a.Link == other.Link
		}
		if kept {
			continue
		}
		return fmt.Sprintf("The %s rule on %s may break %s. Check 'af mask plan', choose a rule that keeps this property "+
			"and refresh the masked copy before checking again.", a.Transform, column, f.fact)
	}
	return ""
}

// A change in either extreme can cause overflow.
func keepsMigrationFact(a masking.Assignment, fact string) bool {
	k := a.KeptFacts()
	switch fact {
	case notNull:
		return k.Null
	case uniqueKey, foreignKey:
		return k.Different
	case valueLength:
		return k.Length
	case integerInput:
		return k.Length && k.CharacterKinds
	case numberSize, rangeError:
		return k.Smallest && k.Biggest
	}
	return false
}

// Detail qualifies the comparison when masking folds the case of email addresses.
func (f MigrationExit) Detail(columns []masking.Assignment) string {
	if f.fact == uniqueKey && slices.ContainsFunc(columns, func(a masking.Assignment) bool { return a.KeptFacts().CaseFolded }) {
		return f.Message + ". " + report.EmailCaseNote
	}
	return f.Message
}
