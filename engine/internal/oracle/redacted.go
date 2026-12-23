package oracle

import (
	"reflect"

	"github.com/antifailure/antifailure/engine/internal/redact"
)

// asWritten are the fields Redacted leaves alone. A program finds a result by
// them, and none can hold a value from a response or a row.
var asWritten = map[redact.Field]bool{
	// Two git commits, from git itself.
	{Of: reflect.TypeFor[Result](), Name: "BaselineRef"}:  true,
	{Of: reflect.TypeFor[Result](), Name: "CandidateRef"}: true,
	// Two environment names, made by env.EnvID. A person removes an environment
	// that was left behind by its name.
	{Of: reflect.TypeFor[Result](), Name: "BaselineEnv"}:  true,
	{Of: reflect.TypeFor[Result](), Name: "CandidateEnv"}: true,
	// Names fixed in this package.
	{Of: reflect.TypeFor[Finding](), Name: "Kind"}:         true,
	{Of: reflect.TypeFor[Finding](), Name: "SeverityName"}: true,
	{Of: reflect.TypeFor[Finding](), Name: "Phase"}:        true,
}

// Redacted returns a copy of the result with its text passed through clean.
// Call it before the result is rendered or encoded. See redact.Copy.
func (r Result) Redacted(clean func(string) string) Result {
	return redact.Copy(r, clean, asWritten)
}
