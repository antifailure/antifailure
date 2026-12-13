package supabase

import (
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// annotation is the metadata a branch carries in its git_branch field.
type annotation struct {
	From       string
	EnvID      string
	Rules      string
	Provenance string
	CreatedAt  time.Time
	// Owner fields (for environment branches)
	OwnerHash string
	HostHash  string
	PID       int
	Expires   time.Time
	// CI run identity (hashes and numbers only, empty or zero outside CI).
	Family  string
	RunID   int64
	Attempt int
	Job     string
}

// String encodes an annotation as one line of key=value pairs.
//
// Percent encoded, so that a value containing a separator cannot forge a second
// field. The values this provider writes are identifiers and hashes and would
// survive naive concatenation; the encoding is here because the next value
// somebody adds might not.
func (a annotation) String() string {
	parts := make([]string, 0, 13)
	add := func(k, v string) {
		if v != "" {
			parts = append(parts, k+"="+url.QueryEscape(v))
		}
	}
	addInt := func(k string, v int) {
		if v != 0 {
			parts = append(parts, k+"="+url.QueryEscape(strconv.Itoa(v)))
		}
	}
	addInt64 := func(k string, v int64) {
		if v != 0 {
			parts = append(parts, k+"="+url.QueryEscape(strconv.FormatInt(v, 10)))
		}
	}
	addTime := func(k string, v time.Time) {
		if !v.IsZero() {
			parts = append(parts, k+"="+url.QueryEscape(v.UTC().Format(time.RFC3339)))
		}
	}
	add("from", a.From)
	add("env", a.EnvID)
	add("rules", a.Rules)
	add("project", a.Provenance)
	if !a.CreatedAt.IsZero() {
		add("created", a.CreatedAt.UTC().Format(time.RFC3339))
	}
	add("owner", a.OwnerHash)
	add("host", a.HostHash)
	addInt("pid", a.PID)
	addTime("expires", a.Expires)
	add("fam", a.Family)
	addInt64("run", a.RunID)
	addInt("att", a.Attempt)
	add("job", a.Job)
	return annotationPrefix + strings.Join(parts, ";")
}

// parseAnnotation reads back what String wrote, and returns an empty annotation
// for anything it did not write.
//
// A branch whose git_branch names a real git branch belongs to somebody's pull
// request, not to us, and reading it as metadata would invent a relationship
// that does not exist.
func parseAnnotation(s string) annotation {
	if !strings.HasPrefix(s, annotationPrefix) {
		return annotation{}
	}
	var a annotation
	for _, part := range strings.Split(strings.TrimPrefix(s, annotationPrefix), ";") {
		key, raw, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		value, err := url.QueryUnescape(raw)
		if err != nil {
			continue
		}
		switch key {
		case "from":
			a.From = value
		case "env":
			a.EnvID = value
		case "rules":
			a.Rules = value
		case "project":
			a.Provenance = value
		case "created":
			if at, err := time.Parse(time.RFC3339, value); err == nil {
				a.CreatedAt = at
			}
		case "owner":
			a.OwnerHash = value
		case "host":
			a.HostHash = value
		case "pid":
			if pid, err := strconv.Atoi(value); err == nil {
				a.PID = pid
			}
		case "expires":
			if at, err := time.Parse(time.RFC3339, value); err == nil {
				a.Expires = at
			}
		case "fam":
			a.Family = value
		case "run":
			if run, err := strconv.ParseInt(value, 10, 64); err == nil {
				a.RunID = run
			}
		case "att":
			if att, err := strconv.Atoi(value); err == nil {
				a.Attempt = att
			}
		case "job":
			a.Job = value
		}
	}
	return a
}

// annotationFromOwner builds an annotation carrying only the owner fields.
func annotationFromOwner(o provider.OwnerRecord) annotation {
	return annotation{
		OwnerHash: o.OwnerHash,
		HostHash:  o.HostHash,
		PID:       o.PID,
		CreatedAt: o.Created,
		Expires:   o.Expires,
		Family:    o.Family,
		RunID:     o.RunID,
		Attempt:   o.Attempt,
		Job:       o.Job,
	}
}

// ownerFromAnnotation extracts an OwnerRecord from an annotation.
func ownerFromAnnotation(a annotation) provider.OwnerRecord {
	return provider.OwnerRecord{
		OwnerHash: a.OwnerHash,
		HostHash:  a.HostHash,
		PID:       a.PID,
		Created:   a.CreatedAt,
		Expires:   a.Expires,
		Family:    a.Family,
		RunID:     a.RunID,
		Attempt:   a.Attempt,
		Job:       a.Job,
	}
}
