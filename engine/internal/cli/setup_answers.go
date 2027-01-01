package cli

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Answers are how an agent or a CI job settles the questions setup would ask.
// They come from a YAML or JSON file, from --answer key=value flags, or both,
// and a flag wins over the file.
//
// A key that holds a secret is refused. Values for secrets come from the
// environment or a hidden prompt, because a file of answers is the thing people
// commit, paste into a ticket or leave in a CI log. The refusal names the key and
// never the value, and it is the same refusal for a flag as for the file.

// collectSetupAnswers merges the file and the flags and checks every key.
func collectSetupAnswers(opts setupOptions) (map[string]string, error) {
	out := map[string]string{}
	if opts.answersFile != "" {
		body, err := os.ReadFile(opts.answersFile) //nolint:gosec // the file the person named on the command line
		if err != nil {
			return nil, fmt.Errorf("setup: read the answers file: %w", err)
		}
		file, err := parseAnswersFile(body)
		if err != nil {
			return nil, fmt.Errorf("setup: the answers file %s: %w", opts.answersFile, err)
		}
		for k, v := range file {
			out[k] = v
		}
	}
	for _, raw := range opts.answerFlags {
		i := strings.IndexByte(raw, '=')
		if i <= 0 {
			return nil, fmt.Errorf("setup: --answer %q must be key=value, for example database.source=no", keyOnly(raw))
		}
		out[raw[:i]] = raw[i+1:]
	}
	if err := checkSetupAnswerKeys(out); err != nil {
		return nil, err
	}
	return out, nil
}

// keyOnly is the part of a flag before the equals sign, for a message. A flag
// with no equals sign has no value in it to hide, but the whole text is not
// needed to say what was wrong.
func keyOnly(raw string) string {
	if i := strings.IndexByte(raw, '='); i >= 0 {
		return raw[:i]
	}
	return raw
}

// parseAnswersFile reads a map of text to text. YAML covers JSON, so one reader
// takes both. The parser's own message is not repeated, because it can quote the
// file, and a file of answers can hold a value that must not reach a terminal.
func parseAnswersFile(body []byte) (map[string]string, error) {
	var raw map[string]any
	if err := yaml.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("is not a YAML or JSON map of key to value")
	}
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		switch t := v.(type) {
		case nil:
			out[k] = ""
		case string:
			out[k] = t
		case bool, int, int64, uint64, float64:
			out[k] = fmt.Sprint(t)
		default:
			return nil, fmt.Errorf("the value of %q is not a single value", k)
		}
	}
	return out, nil
}

// checkSetupAnswerKeys refuses a secret-looking key and an unknown one. The
// refusal for an unknown key lists what would have worked, the way the draft's
// own refusal does for an id it does not know.
func checkSetupAnswerKeys(answers map[string]string) error {
	for _, k := range sortedAnswerKeys(answers) {
		if isSecretAnswerKey(k) {
			return fmt.Errorf("setup: %s looks like a secret. Values for secrets come from environment variables or a hidden prompt, and are never read from an answers file or a flag", k)
		}
		if !isKnownAnswerKey(k) {
			return fmt.Errorf("setup: %s is not an answer setup takes. The keys are database.source, database.source_url_env, database.seed, mask.<schema.table.column>, database.present, service.<name>.port, service.<name>.command, service.<name>.context, cron.<name>.target and migration.<question>", k)
		}
	}
	return nil
}

// isSecretAnswerKey reports a key whose name holds a secret. A dotted key is an
// init id or a masking column, so only the capitalised variable names are read
// for their last word, which is where SECRET, TOKEN, KEY, URL and similar sit.
func isSecretAnswerKey(key string) bool {
	if strings.HasPrefix(strings.ToLower(key), "secret.") {
		return true
	}
	if strings.Contains(key, ".") {
		return false
	}
	last := key
	if i := strings.LastIndex(key, "_"); i >= 0 {
		last = key[i+1:]
	}
	switch strings.ToUpper(last) {
	case "SECRET", "TOKEN", "PASSWORD", "KEY", "URL", "DSN":
		return true
	}
	return false
}

// isKnownAnswerKey reports a key setup or the draft will read.
func isKnownAnswerKey(key string) bool {
	switch key {
	case "database.source", "database.source_url_env", "database.seed", "database.present":
		return true
	}
	if strings.HasPrefix(key, "mask.") {
		return strings.Count(strings.TrimPrefix(key, "mask."), ".") >= 2
	}
	return isInitAnswerKey(key)
}

// isInitAnswerKey reports an answer the draft reads, so setup passes it on.
func isInitAnswerKey(key string) bool {
	if key == "database.present" {
		return true
	}
	for _, prefix := range []string{"service.", "cron.", "migration."} {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

// parseYesNo reads a yes or no answer. An empty answer is no, which is the
// default the question names.
func parseYesNo(v string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "no", "n":
		return false, nil
	case "yes", "y":
		return true, nil
	}
	return false, fmt.Errorf("setup: database.source must be yes or no, not %q", strings.TrimSpace(v))
}

// parseMaskAnswer reads "<transform>" or "<transform>: <reason>". A decision
// nobody gave a reason for gets the default one, so the file always says who
// decided.
func parseMaskAnswer(v string) (transform, reason string, err error) {
	v = strings.TrimSpace(v)
	if i := strings.IndexByte(v, ':'); i >= 0 {
		transform = strings.TrimSpace(v[:i])
		reason = strings.TrimSpace(v[i+1:])
	} else {
		transform = v
	}
	if transform == "" || strings.ContainsAny(transform, " \t") {
		return "", "", fmt.Errorf("setup: a masking answer is the transform, then an optional reason after a colon, for example preserve: operator tool account id")
	}
	if reason == "" {
		reason = defaultMaskReason
	}
	return transform, reason, nil
}

// sortedAnswerKeys keeps every message about answers in the same order.
func sortedAnswerKeys(answers map[string]string) []string {
	keys := make([]string, 0, len(answers))
	for k := range answers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
