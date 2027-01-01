package verify

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"io"
	"strings"
)

// AppliedRule carries no sample, pattern, prefix or user supplied link.
type AppliedRule struct {
	Transform string `json:"transform"`
	Group     int    `json:"group,omitempty"`
	Cascade   string `json:"cascade,omitempty"`
}

// maxApplied is how long the packed list may be, and maxAppliedPlain what it may open to.
// Without the list a failed migration says "could not tell" more often. A copy that
// cannot be stored is worse.
const (
	maxApplied      = 128 << 10
	maxAppliedPlain = 32 << 20
)

// PackApplied is the rule of every column as one string. The signature covers the string
// as it stands, so another version may compress in another way. An empty string means that
// there is no list.
func PackApplied(rules map[string]AppliedRule) string {
	if len(rules) == 0 {
		return ""
	}
	plain, err := json.Marshal(rules)
	if err != nil {
		return ""
	}
	var out strings.Builder
	text := base64.NewEncoder(base64.StdEncoding, &out)
	pack := gzip.NewWriter(text)
	if _, err := pack.Write(plain); err != nil || pack.Close() != nil || text.Close() != nil || out.Len() > maxApplied {
		return ""
	}
	return out.String()
}

// AppliedRules opens the list again. What cannot be read is no list.
func (r Report) AppliedRules() map[string]AppliedRule {
	packed, err := base64.StdEncoding.DecodeString(r.Applied)
	if err != nil || len(packed) == 0 {
		return nil
	}
	open, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		return nil
	}
	plain, err := io.ReadAll(io.LimitReader(open, maxAppliedPlain+1))
	if err != nil || len(plain) > maxAppliedPlain {
		return nil
	}
	var rules map[string]AppliedRule
	if json.Unmarshal(plain, &rules) != nil {
		return nil
	}
	return rules
}
