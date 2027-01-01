package report

import "github.com/antifailure/antifailure/engine/internal/migrationtext"

// EmailCaseNote explains a duplicate that only the copy's email rule makes.
const EmailCaseNote = migrationtext.EmailCaseNote

var brokenConstraint = migrationtext.BrokenConstraint

// MigrationLog is migrationtext.Log.
func MigrationLog(log string) string { return migrationtext.Log(log) }

// MigrationSentences is migrationtext.Sentences.
func MigrationSentences(line string) []string { return migrationtext.Sentences(line) }

func safeStartMessage(s string) bool { return migrationtext.SafeStart(s) }
