package uiinspect

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Whether the target branch has the same defect.
//
// What would stop a change is looked for again in the application as it was
// before it. Only "it is there too" lets a change off. "It is not there" and "I
// could not look" are two answers, and neither is ever read as the other.

// Before is what the target branch answered about one finding.
type Before string

const (
	// BeforeSeen is a defect the target branch has too.
	BeforeSeen Before = "seen"
	// BeforeNotSeen is one it does not have, looked for twice.
	BeforeNotSeen Before = "not seen"
	// BeforeUnknown is everything else.
	BeforeUnknown Before = "no answer"
)

// Answer is that, with the reason for anything but BeforeSeen.
type Answer struct {
	Before Before
	Why    string
	// Aside is the reason for which what only looks wrong, and has no answer, is said
	// with what could not be checked.
	Aside Aside
}

// Aside is such a reason.
type Aside string

// AsideOther is a finding nobody asked about, because another one was already known to
// be new. That one stops the change. When it is gone or ignored, this one is asked about
// in the next run.
const AsideOther Aside = "another is new"

// Question is a finding of this report, to be looked for elsewhere. Ask holds raw
// addresses and names from the page. It goes to the runner and nowhere else.
type Question struct {
	Key string          `json:"key"`
	Ask json.RawMessage `json:"ask"`
	// Looks is whether the finding only looks wrong. Then it is new only when it
	// shows each time this change is looked at again.
	Looks bool `json:"looks,omitempty"`
}

// Ask is the question about the finding at place i.
func Ask(r *Report, i int) Question {
	return Question{Key: strconv.Itoa(i), Ask: r.Findings[i].Ask, Looks: looks[r.Findings[i].Kind]}
}

// looks are the kinds a person sees and can work around. When nobody can say
// whether the target branch has one, it is a warning. Every other kind is something
// that does not work, and then nobody can tell whether the change is ready. Neither is
// held against the change, because that would blame it for what may be older.
//
// This is for a target branch that was asked. When it was not, because the change can
// decide what it would show, a defect of any kind can be the change's own, and none is
// only a warning.
var looks = map[string]bool{
	"page_overflow": true, "text_clipped": true, "text_truncated": true, "text_overlap": true,
	"low_contrast": true, "small_target": true, "unnamed_control": true, "focus_invisible": true,
	"layout_shift": true, "text_breaks_when_longer": true, "text_breaks_when_larger": true,
	"not_sized_for_phones": true, "zoom_locked": true, "button_wraps": true, "thin_small_text": true,
	"out_of_line": true, "animates_layout": true, "almost_a_token": true, "under_browser_bar": true,
	"poor_preview": true, "hidden_under_header": true,
}

// Blocking is the place in r.Findings of everything that would fail the check,
// what does not work first and then what looks wrong.
func Blocking(r *Report, cfg *schema.UI, policy report.Policy) []int {
	if r == nil || r.Verdict == "blocked" {
		return nil
	}
	var out []int
	for i, f := range r.Findings {
		if kept, _ := Ignored([]Finding{f}, ignoreRules(cfg)); len(kept) == 0 {
			continue
		}
		if level, _, _ := judge(r, f, policy); level == report.LevelFail {
			out = append(out, i)
		}
	}
	slices.SortStableFunc(out, func(a, b int) int {
		x, y := looks[r.Findings[a].Kind], looks[r.Findings[b].Kind]
		switch {
		case x == y:
			return 0
		case y:
			return -1
		}
		return 1
	})
	return out
}

func ignoreRules(cfg *schema.UI) []schema.UIIgnore {
	if cfg == nil {
		return nil
	}
	return cfg.Ignore
}

// weighed is the level of a finding that would fail the check, once it is known
// what the target branch says, and the sentence that tells it.
//
// open is one that belongs with what could not be checked, and not with the
// problems to fix.
func weighed(r *Report, f Finding) (level report.Level, said string, open bool) {
	level, said = weighedBy(r, f)
	if f.Before == nil {
		return level, said, r.NotCompared != ""
	}
	return level, said, f.Before.Before == BeforeUnknown && (!looks[f.Kind] || otherIsNew(r, f.Before))
}

// otherIsNew is whether an answer is missing because another finding is new. That has to
// be so in this very report.
func otherIsNew(r *Report, a *Answer) bool {
	return a.Aside == AsideOther && slices.ContainsFunc(r.Findings, func(f Finding) bool {
		return f.Before != nil && f.Before.Before == BeforeNotSeen
	})
}

func weighedBy(r *Report, f Finding) (report.Level, string) {
	switch {
	case f.Before == nil && r.NotCompared == "":
		return report.LevelFail, ""
	case f.Before == nil:
		return report.LevelFail, " Nobody knows whether this change made it, because the target branch was not asked."
	case f.Before.Before == BeforeSeen:
		return report.LevelWarn, " It was there before this change. The same check on the same page shows it on the target branch too."
	case f.Before.Before == BeforeNotSeen:
		return report.LevelFail, " It is new: " + f.Before.Why + "."
	}
	return report.LevelWarn, " Whether the target branch has it too is not known, because " + f.Before.Why + "."
}

// NotAsked says once why no finding could be looked for on the target branch, and what
// to do about it. The findings themselves only say that it was so, because one reason
// holds for all of them. It is empty when the target branch was asked, and when there
// was nothing to ask about.
func NotAsked(r *Report) []report.Unfinished {
	if r == nil {
		return nil
	}
	var out []report.Unfinished
	for _, one := range append([]*Report{r}, r.Also...) {
		if one.NotCompared == "" {
			continue
		}
		said := report.Unfinished{Check: report.ComparisonNotMade, Reason: one.NotCompared +
			". Look at each problem and decide whether this change made it. The next run compares again if this reason is gone."}
		if !slices.Contains(out, said) {
			out = append(out, said)
		}
	}
	return out
}

// DecodeAnswers reads what the runner says of the questions it was given. A
// question without a readable answer has none.
func DecodeAnswers(raw json.RawMessage) map[string]Answer {
	var doc struct {
		Detail  string            `json:"detail"`
		Answers []json.RawMessage `json:"answers"`
	}
	out := map[string]Answer{}
	if json.Unmarshal(raw, &doc) != nil {
		return out
	}
	for _, r := range doc.Answers {
		var a struct {
			Key    string `json:"key"`
			Answer Before `json:"answer"`
			Why    string `json:"why"`
			Aside  Aside  `json:"aside"`
		}
		if json.Unmarshal(r, &a) != nil || a.Key == "" {
			continue
		}
		if a.Answer != BeforeSeen && a.Answer != BeforeNotSeen {
			a.Answer = BeforeUnknown
		}
		if a.Why = strings.TrimSpace(words(a.Why)); a.Why == "" {
			a.Why = "the runner did not say why"
		}
		out[a.Key] = Answer{Before: a.Answer, Why: a.Why, Aside: a.Aside}
	}
	return out
}
