package masking

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// probeKeyOverride is a test-only override for newProbeKey.
// When set, newProbeKey returns this key instead of generating a random one.
var probeKeyOverride *Key

// CheckResult is the result of evaluating a CHECK constraint against
// transformed values.
type CheckResult struct {
	OK       bool
	Rejected int     // how many of the provided values (by position) made a check false or could not be stored
	Total    int     // len(values)
	Failing  *string // one rejected value, only when wantExample is true; never a real value or derived from one
}

// CheckProber is an interface for evaluating CHECK constraints against
// generated values. Implementations query the database or simulate the
// evaluation.
type CheckProber interface {
	// Sample returns up to limit distinct non-null values from the column,
	// ordered by primary key (or ctid when no primary key). The values are
	// read in a read-only transaction with the same timeout as Evaluate.
	// Errors are wrapped without any value in the text.
	Sample(ctx context.Context, t Table, column ColumnInfo, limit int) ([]*string, error)

	// Evaluate returns a CheckResult for the checks and EVERY value (a nil
	// value is SQL NULL) written to column. OK is true only when every
	// check evaluates to true or null (a CHECK passes on null). Rejected is
	// how many of the values (counted by position, so duplicates and nulls
	// count each) made a check false or could not be stored. Total is
	// len(values). Failing is filled ONLY when wantExample is true (one
	// rejected value). An error means it could not be decided.
	Evaluate(ctx context.Context, t Table, column ColumnInfo, checks []Check, values []*string, wantExample bool) (CheckResult, error)

	// Admissible returns the subset of values that every SINGLE column check
	// (len(check.Columns)==1 and equal to the column) evaluates to true or
	// null for. A multi column check does not filter (it cannot be decided
	// without the other columns): those values are left in. Volatility and
	// unprovable handling are exactly as in Evaluate (return the same errors).
	// The returned slice preserves the order of the input values.
	// This is now only used as a fallback for an EMPTY table (Sample returns
	// nothing, no error). See proveChecks.
	Admissible(ctx context.Context, t Table, column ColumnInfo, checks []Check, values []*string) ([]*string, error)
}

// UnprovableError is returned when a check cannot be tested.
type UnprovableError struct {
	Reason string
}

func (e *UnprovableError) Error() string {
	return "the check cannot be tested: " + e.Reason
}

// IsUnprovable reports whether err is an UnprovableError.
func IsUnprovable(err error) bool {
	var u *UnprovableError
	return errors.As(err, &u)
}

// sqlstateRe matches a SQLSTATE code in an error message.
var sqlstateRe = regexp.MustCompile(`\(SQLSTATE ([A-Z0-9]{5})\)`)

// extractSQLState returns the SQLSTATE code from an error if present,
// otherwise returns an empty string.
func extractSQLState(err error) string {
	if err == nil {
		return ""
	}
	matches := sqlstateRe.FindStringSubmatch(err.Error())
	if len(matches) == 2 {
		return matches[1]
	}
	return ""
}

// probeErrorMessage formats a database probe error according to R4:
// a fixed sentence plus the SQLSTATE code if available.
func probeErrorMessage(err error) string {
	sqlstate := extractSQLState(err)
	if sqlstate != "" {
		return fmt.Sprintf("the test query failed (SQLSTATE %s)", sqlstate)
	}
	return "the test query failed"
}

// Probing returns a copy of the rule set with the prober set and a
// fresh random probe key. The key is generated once per call and held in
// memory only; it is never written, logged, or derived from anything.
func (rs *RuleSet) Probing(p CheckProber) *RuleSet {
	clone := *rs
	clone.prober = p
	clone.probeKey = newProbeKey()
	return &clone
}

// probeInputs returns at most 400 distinct non empty, non nil strings,
// deterministic: fixed shapes covering common patterns (plus lowercase versions
// of those containing capitals), deterministic strings of various lengths from
// three alphabets, plus additional shapes for empty-table fallbacks: digit
// strings 1-12, lowercase domains, slugs/keys, ISO dates/timestamps, IPs,
// hex strings (32/40/64), lowercase UUID, booleans, numbers, paths, lowercase
// emails, and valid JSON documents. The shortest has length 1 and the longest
// 255. The total is capped at 400.
func probeInputs() []*string {
	// Fixed alphabet mixing upper and lower case.
	const alphabetMixed = "aBcDeFgHiJkLmNoPqRsTuVwXyZ"
	// Lowercase letters and digits.
	const alphabetLower = "abcdefghijklmnopqrstuvwxyz0123456789"
	// Lowercase letters, digits, underscore, hyphen.
	const alphabetLowerSep = "abcdefghijklmnopqrstuvwxyz0123456789_-"
	// First character for alphabetLowerSep: letter or digit only.
	const alphabetLowerSepFirst = "abcdefghijklmnopqrstuvwxyz0123456789"

	// Fixed shapes that cover common patterns.
	fixed := []string{
		"a",
		"Ab",
		"John Smith",
		"O'Neil-Smith",
		"jane.doe+tag@Example.COM",
		"UPPER CASE TEXT",
		"mixed Case Text 123",
		"+1 (555) 010-9999",
		"https://example.com/a/b?x=1&y=2",
		"123 Main Street, Apt 4",
		"550e8400-e29b-41d4-a716-446655440000",
		"   padded   ",
		"tabs\tand\nnewlines",
		"unicode éüñ 日本語",
		"1234567890",
		"!@#$%^&*()",
		"lowercase",
		"UPPERCASE",
		"CamelCase",
		"snake_case",
		"kebab-case",
		"email@domain.example",
		"http://localhost:8080/path",
	}

	// Additional shapes for empty-table synthetic fallbacks.
	// Digit strings of lengths 1 to 12.
	digitStrings := []string{
		"1", "12", "123", "1234", "12345", "123456", "1234567",
		"12345678", "123456789", "1234567890", "12345678901", "123456789012",
		"0000", "9999", "000000", "999999",
	}
	// Lowercase domain names.
	domainStrings := []string{
		"example.com", "sub.example.co.uk", "a-b.example.org",
		"my-host.io", "x.y", "test.example.com", "api.service.internal",
	}
	// Slugs and keys.
	slugStrings := []string{
		"my-slug-1", "snake_case_key", "a1b2c3", "v1.2.3", "ab",
		"feature-flag", "config_key", "item-123",
	}
	// ISO dates and timestamps.
	dateStrings := []string{
		"2026-01-02", "2026-01-02 03:04:05", "2026-01-02T03:04:05Z",
		"2025-12-31", "2025-12-31 23:59:59", "2025-12-31T23:59:59Z",
	}
	// IPs.
	ipStrings := []string{
		"192.168.0.1", "10.0.0.1/24", "::1", "127.0.0.1", "2001:db8::1",
	}
	// Hex strings of 32, 40, 64 lowercase characters.
	hexStrings := []string{
		"0123456789abcdef0123456789abcdef",                                 // 32
		"0123456789abcdef0123456789abcdef01234567",                         // 40
		"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", // 64
	}
	// Lowercase UUID.
	uuidStrings := []string{
		"550e8400-e29b-41d4-a716-446655440000",
		"6ba7b810-9dad-11d1-80b4-00c04fd430c8",
	}
	// Booleans and numbers.
	boolNumberStrings := []string{
		"true", "false", "t", "f", "0", "1", "-1", "3.14",
	}
	// Paths.
	pathStrings := []string{
		"/", "/a/b/c", "a/b/c.txt", "/home/user/file.txt", "relative/path",
	}
	// Emails in lower case.
	emailStrings := []string{
		"a@b.test", "jane.doe@example.com", "user+tag@sub.example.test",
		"test@localhost", "admin@internal.example",
	}
	// Valid JSON documents (null is excluded).
	jsonStrings := []string{
		"{}", "[]", "{\"a\": 1}", "{\"k\": \"v\", \"n\": [1, 2, 3]}",
		"[1, 2, 3]", "\"text\"", "123",
	}

	// Deterministic strings of various lengths.
	lengths := []int{1, 2, 3, 4, 5, 8, 10, 12, 16, 20, 24, 32, 40, 48, 63, 64, 65, 100, 128, 200, 255}

	var out []*string
	seen := map[string]bool{}

	// Helper to append a string if not seen, returning a pointer to a new copy.
	appendUnique := func(s string) {
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		copy := s
		out = append(out, &copy)
	}

	// Add fixed shapes first.
	for _, s := range fixed {
		appendUnique(s)
	}

	// Add lowercase versions of fixed shapes that contain capitals.
	for _, s := range fixed {
		lower := strings.ToLower(s)
		if lower != s {
			appendUnique(lower)
		}
	}

	// Add additional shapes for empty-table fallbacks.
	for _, s := range digitStrings {
		appendUnique(s)
	}
	for _, s := range domainStrings {
		appendUnique(s)
	}
	for _, s := range slugStrings {
		appendUnique(s)
	}
	for _, s := range dateStrings {
		appendUnique(s)
	}
	for _, s := range ipStrings {
		appendUnique(s)
	}
	for _, s := range hexStrings {
		appendUnique(s)
	}
	for _, s := range uuidStrings {
		appendUnique(s)
	}
	for _, s := range boolNumberStrings {
		appendUnique(s)
	}
	for _, s := range pathStrings {
		appendUnique(s)
	}
	for _, s := range emailStrings {
		appendUnique(s)
	}
	for _, s := range jsonStrings {
		appendUnique(s)
	}

	// Add deterministic strings of specified lengths using three alphabets.
	for _, l := range lengths {
		if len(out) >= 400 {
			break
		}
		// Mixed case alphabet.
		var b strings.Builder
		b.Grow(l)
		for i := 0; i < l; i++ {
			b.WriteByte(alphabetMixed[i%len(alphabetMixed)])
		}
		appendUnique(b.String())
		if len(out) >= 400 {
			break
		}
		// All lowercase letters and digits.
		b.Reset()
		b.Grow(l)
		for i := 0; i < l; i++ {
			b.WriteByte(alphabetLower[i%len(alphabetLower)])
		}
		appendUnique(b.String())
		if len(out) >= 400 {
			break
		}
		// Lowercase with underscore and hyphen (first char letter or digit).
		b.Reset()
		b.Grow(l)
		if l > 0 {
			b.WriteByte(alphabetLowerSepFirst[0])
		}
		for i := 1; i < l; i++ {
			b.WriteByte(alphabetLowerSep[i%len(alphabetLowerSep)])
		}
		appendUnique(b.String())
	}

	// Cap at 400.
	if len(out) > 400 {
		out = out[:400]
	}

	return out
}

// newProbeKey returns a fresh random probe key for this probing run.
// The key is generated once per call and held in memory only; it is never
// written, logged, or derived from anything. For tests, see
// SetProbeKeyForTest in export_probe_internal_test.go.
func newProbeKey() *Key {
	if probeKeyOverride != nil {
		return probeKeyOverride
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		// This should never happen; rand.Read only fails on catastrophic
		// system failure. Panic is acceptable here.
		panic("masking: crypto/rand failed: " + err.Error())
	}
	k, _ := NewKeyFromBytes(raw[:])
	return k
}

// checkCandidates returns an ordered, deduplicated list of candidate
// transforms to try for the given assignment and column info.
// Order: first the assignment's own transform when it is neither "" nor
// preserve; then, for a text like column (looksSensitive and not JSON)
// free_text and hash_hex, then the matches: transforms the checks imply
// (see patternCandidates); for JSON empty_json; then nullify when the column
// is nullable. Drops any candidate that is not PreservesUniqueness when the
// column is unique; drops nullify when the column is not nullable; skips
// candidates that do not exist in the registry.
func checkCandidates(a Assignment, cc ColumnInfo, checks []Check) []string {
	var candidates []string
	seen := map[string]bool{}

	add := func(name string) {
		if name == "" || name == PreserveTransform {
			return
		}
		if _, ok := Lookup(name); !ok {
			return
		}
		if !seen[name] {
			seen[name] = true
			candidates = append(candidates, name)
		}
	}

	// 1. Assignment's own transform.
	if a.Transform != "" && a.Transform != PreserveTransform {
		add(a.Transform)
	}

	// 2a. For an array of text a scalar transform writes one string where an
	// array belongs, so every sample is rejected whatever the check says. The
	// element wise forms keep the number of elements, which is what a
	// cardinality or array_length check looks at.
	if elem, isArray := arrayElementType(a.Column); isArray && textElement(elem) {
		add("each:free_text")
		add("each:hash_hex")
	}

	// 2. For text-like columns (looksSensitive and not JSON).
	if looksSensitive(cc) && !isJSON(cc) && !isTextArray(a.Column) {
		if a.unknown && inUnique(a.Column) {
			// Not hash_hex: on a short value it repeats, and the run stops.
			add("string_remap")
		} else {
			add("free_text")
			add("hash_hex")
		}
		// A CHECK that is a pattern or one constant is met by generated text
		// that matches it. The probe below still decides each one.
		for _, name := range patternCandidates(checks, a.Column.Name) {
			add(name)
		}
	}

	// 3. For JSON columns.
	if isJSON(cc) {
		add("empty_json")
	}

	// 4. nullify when nullable.
	if a.Column.Nullable {
		add("nullify")
	}

	// Filter by uniqueness requirement.
	if a.Column.Unique {
		filtered := candidates[:0]
		for _, c := range candidates {
			t, ok := Lookup(c)
			if ok && t.PreservesUniqueness() {
				filtered = append(filtered, c)
			}
		}
		candidates = filtered
	} else if a.unknown && inUnique(a.Column) {
		// The index covers other columns too. Two NULLs do not collide in it
		// unless it says so.
		filtered := candidates[:0]
		for _, c := range candidates {
			if t, ok := Lookup(c); ok && (t.PreservesUniqueness() || c == "nullify" && !a.Column.UniqueNullsCollide) {
				filtered = append(filtered, c)
			}
		}
		candidates = filtered
	}

	// Filter nullify for non-nullable columns.
	filtered := candidates[:0]
	for _, c := range candidates {
		if c == "nullify" && !a.Column.Nullable {
			continue
		}
		filtered = append(filtered, c)
	}
	candidates = filtered

	return candidates
}

// proveChecks tries each candidate transform against all covering checks
// using the prober. Returns the winning transform, the list of tried
// candidates (with failure reasons), and an error if something went wrong
// other than a candidate failing.
// probeKey is the random key for this probing run; it is passed explicitly
// so that no global or fixed key is used.
func proveChecks(ctx context.Context, p CheckProber, a Assignment, cc ColumnInfo, checks []Check, probeKey *Key) (string, []string, error) {
	candidates := checkCandidates(a, cc, checks)
	var tried []string

	// Get real inputs from the column's actual data. If the table is empty
	// (Sample returns nothing, no error), fall back to synthetic inputs
	// filtered by Admissible. If that's empty or errors, we cannot decide.
	realInputs, err := p.Sample(ctx, a.Table, a.Column, 200)
	if err != nil {
		// If Sample returns an error, treat all candidates as untestable.
		sampleReason := "could not be tested: " + probeErrorMessage(err)
		for _, candidate := range candidates {
			tried = append(tried, fmt.Sprintf("%s (%s)", candidate, sampleReason))
		}
		return "", tried, err
	}

	var inputs []*string
	if len(realInputs) > 0 {
		inputs = topUpWithSynthetic(ctx, p, a, checks, realInputs)
	} else {
		// Empty table: fall back to synthetic inputs filtered by Admissible.
		admissibleInputs, err := p.Admissible(ctx, a.Table, a.Column, checks, probeInputs())
		if err != nil {
			admissibleReason := "could not be tested: " + probeErrorMessage(err)
			for _, candidate := range candidates {
				tried = append(tried, fmt.Sprintf("%s (%s)", candidate, admissibleReason))
			}
			return "", tried, err
		}
		if len(admissibleInputs) == 0 {
			// No usable inputs at all.
			for _, candidate := range candidates {
				tried = append(tried, fmt.Sprintf("%s (could not be tested: no usable inputs)", candidate))
			}
			return "", tried, fmt.Errorf("no usable inputs for probe")
		}
		inputs = admissibleInputs
	}

	for _, candidate := range candidates {
		trial := inputs
		if candidate == shapeRemap && len(realInputs) > 0 {
			// Keep every real row. Synthetic addresses and cards cannot be
			// inputs to this permutation, even when the column accepts them.
			trial = append([]*string(nil), realInputs...)
			for _, v := range inputs[len(realInputs):] {
				if v == nil {
					continue
				}
				if _, err := safeShape(probeKey.Sub(Column{Link: candidate}), *v); err == nil {
					trial = append(trial, v)
				}
			}
		}
		res, err := evaluateTransform(ctx, p, a, a.Table, a.Column, checks, candidate, trial, probeKey, false)
		if err != nil {
			var evalReason string
			if IsApplyError(err) {
				evalReason = "could not be tested: the transform could not run on this column's values"
			} else if IsUnprovable(err) {
				evalReason = "could not be tested: " + err.Error()
			} else {
				evalReason = "could not be tested: " + probeErrorMessage(err)
			}
			tried = append(tried, fmt.Sprintf("%s (%s)", candidate, evalReason))
			continue
		}

		if res.OK {
			return candidate, tried, nil
		}

		// Record the counts for the tried list (used in Problem message).
		// No failing example here - that comes from the synthetic step.
		tried = append(tried, fmt.Sprintf("%s (fails: %d of %d sampled values rejected)", candidate, res.Rejected, res.Total))
	}

	return "", tried, nil
}

// probeRealInputsMinimum is the number of distinct real inputs below which a
// candidate is also tried on synthetic inputs. A handful of real values can
// all pass a transform's output check by chance, so the probe needs more.
const probeRealInputsMinimum = 64

// probeInputsLimit caps the inputs one candidate is evaluated on.
const probeInputsLimit = 400

// topUpWithSynthetic returns the real inputs, topped up with the admissible
// synthetic inputs when there are fewer than probeRealInputsMinimum distinct
// real values. Synthetic values already present (by value) are skipped, and
// the total is capped at probeInputsLimit. An Admissible error is not fatal:
// the real inputs are kept.
func topUpWithSynthetic(ctx context.Context, p CheckProber, a Assignment, checks []Check, real []*string) []*string {
	seen := map[string]bool{}
	for _, v := range real {
		if v != nil {
			seen[*v] = true
		}
	}
	if len(seen) >= probeRealInputsMinimum {
		return real
	}
	synthetic, err := p.Admissible(ctx, a.Table, a.Column, checks, probeInputs())
	if err != nil {
		return real
	}
	inputs := append([]*string{}, real...)
	for _, v := range synthetic {
		if len(inputs) >= probeInputsLimit {
			break
		}
		if v == nil || seen[*v] {
			continue
		}
		seen[*v] = true
		inputs = append(inputs, v)
	}
	return inputs
}

// sampleOutputsWithInputs is like sampleOutputs but uses the provided inputs
// and the provided probe key. The key is passed explicitly so that no global
// or fixed key is used.
func sampleOutputsWithInputs(transform string, a Assignment, inputs []*string, probeKey *Key) ([]*string, error) {
	t, ok := Lookup(transform)
	if !ok {
		return nil, fmt.Errorf("transform %q does not exist", transform)
	}

	col := Column{
		Schema: a.Table.Schema,
		Table:  a.Table.Name,
		Name:   a.Column.Name,
		Link:   transform,

		keepKeys: a.KeepKeys, json: holdsJSON(a.Column),
	}

	var outputs []*string
	seen := map[string]bool{}

	for _, in := range inputs {
		out, err := t.Apply(probeKey, col, in)
		if err != nil {
			return nil, fmt.Errorf("transform %q: %w", transform, err)
		}
		// nil stays nil.
		if out == nil {
			key := "<nil>"
			if !seen[key] {
				seen[key] = true
				outputs = append(outputs, nil)
			}
			continue
		}
		key := *out
		if !seen[key] {
			seen[key] = true
			outputs = append(outputs, out)
		}
	}

	// Cap at 160.
	if len(outputs) > 160 {
		outputs = outputs[:160]
	}

	return outputs, nil
}

// isTextArray reports whether the column is an array whose elements are text.
func isTextArray(c ColumnInfo) bool {
	elem, ok := arrayElementType(c)
	return ok && textElement(elem)
}
