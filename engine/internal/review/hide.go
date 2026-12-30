package review

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/credentials"
	"github.com/antifailure/antifailure/engine/internal/modelcall"
	"github.com/antifailure/antifailure/engine/internal/redact"
)

// hider takes secrets out of the files that a model is shown.
//
// A file is cleaned as a whole and before anything is cut from it, because a private
// key stands on many lines and a view can hold only some of them. Each secret
// becomes a mark, the same one wherever it is repeated, so that the model still sees
// what the code does with it. The number of lines stays, because findings are placed
// by line.
type hider struct {
	known *redact.Redactor
	marks map[string]string
	// values are what the marks stand for, in the order of their numbers.
	values []string
	// seen are the lookups on the line that was asked about last. A line can be very long
	// and have thousands of values.
	seen lookups
	// places are where something was hidden.
	places []place
	// real is the path of the file that is being read, which a clean name stands for.
	real string
	// repeats are the hidden values that are hidden wherever they stand again, without
	// quotes, and each with the text that was hidden first.
	repeats map[string]string
	// long says that a value on several lines was hidden.
	long bool
	// lost are the places in each file of the lines that the change takes away, in the order
	// in which the text that is about to be sent has them.
	lost map[string][]int
	// unread are the files made to hold secrets, and withheld those out of which a
	// key could not be taken. None of them is shown.
	unread, withheld []string
}

// named is a file with no secret in any name that is said about it. It is not ok when
// one is still there, and then the file must not be shown.
func (h *hider) named(ctx context.Context, f change.File) (change.File, bool) {
	real := f.Path
	// Each is text that somebody chose. From here on the file is called by its clean
	// name, in the report too.
	for _, name := range []*string{&f.Path, &f.OldPath, &f.Gone} {
		if *name == "" {
			continue
		}
		clean, ok := h.path(ctx, *name)
		if !ok {
			h.withheld = append(h.withheld, h.called(ctx, real))
			return f, false
		}
		*name = clean
	}
	h.real = real
	return f, true
}

// open is a file that may be shown once its contents are clean, under its clean name.
func (h *hider) open(ctx context.Context, reader FileReader, f change.File) (change.File, bool) {
	real := f
	f, ok := h.named(ctx, f)
	if !ok {
		return f, false
	}
	for _, l := range f.AddedLines {
		if isBroken(l.Text) {
			h.places = append(h.places, place{at: fmt.Sprintf("%s:%d", f.Path, l.N), broken: true})
		}
	}
	if marks.MatchString(real.Path) {
		h.places = append(h.places, place{at: f.Path, forged: true})
	}
	// A shell runs a script whatever it is called, so its name alone cannot keep it from
	// the review.
	if !keepsSecrets(real.Path) || f.Script || f.WasScript {
		return f, true
	}
	now, known := "", false
	if len(real.RemovedLines) > 0 && real.Status != change.StatusDeleted {
		now, known, _ = fetchContent(ctx, reader, real, real.Path)
	}
	switch {
	// Of a file whose removed lines are not all here nobody can say that they were secrets.
	case !real.RemovedCut && h.onlySecrets(ctx, real) && h.losesOnlySecrets(ctx, asItWas(real, now, known)):
		h.unread = append(h.unread, f.Path)
	case !isEnv(real.Path):
		// What the change did to it is more than secrets, or cannot be told from them.
		h.withheld = append(h.withheld, f.Path)
	default:
		return f, true
	}
	return f, false
}

var (
	// pemEdge is the first or the last line of a key or a certificate, and ofKey is a
	// line between the two, also one that is written into strings.
	pemEdge = regexp.MustCompile(`^\s*-----(BEGIN|END) [A-Z0-9 ]+-----\s*$`)
	ofKey   = regexp.MustCompile("^[\\s\"'`+,;]*(?:[A-Z][A-Za-z-]*: .*|[A-Za-z0-9+/=]*(?:\\\\[nr])*)[\\s\"'`+,;]*$")
	// keyEnd is the last line of a private key.
	keyEnd = regexp.MustCompile(`-----END [A-Z0-9 ]*PRIVATE KEY`)
)

// losesOnlySecrets says of a file made to hold secrets that the change takes nothing but
// them out of it. A key that is gone can go unread, and a command cannot.
func (h *hider) losesOnlySecrets(ctx context.Context, was old) bool {
	inside := false
	for i, line := range was.lines {
		edge := pemEdge.FindStringSubmatch(line)
		if edge != nil {
			inside = edge[1] == "BEGIN"
		}
		if was.of[i] != 0 && edge == nil && (!inside || !ofKey.MatchString(line)) && !remark.MatchString(line) && !h.isSecret(ctx, line) {
			return false
		}
	}
	return true
}

// old is a file as it was before the change, as far as anybody can tell.
type old struct {
	lines []string
	// removed are the lines that the change takes away, in their order, and of tells
	// which of them each line is, counted from one.
	removed []change.RemovedLine
	of      map[int]int
}

func (o old) text() string { return strings.Join(o.lines, "\n") }

// asItWas puts a file together as it was. now is what it holds after the change, when
// that is known, and without it there are only the lines that the change takes away.
func asItWas(f change.File, now string, known bool) old {
	o := old{removed: slices.Clone(f.RemovedLines), of: map[int]int{}}
	slices.SortStableFunc(o.removed, func(a, b change.RemovedLine) int { return cmp.Compare(a.At, b.At) })
	upTo := func(at int) {
		for len(o.of) < len(o.removed) && o.removed[len(o.of)].At <= at {
			l := o.removed[len(o.of)]
			o.lines = append(o.lines, strings.ReplaceAll(l.Text, "\n", " "))
			o.of[len(o.lines)-1] = len(o.of) + 1
		}
	}
	if known && f.Status != change.StatusDeleted {
		added := addedSet(f)
		for i, line := range splitLines(now) {
			upTo(i + 1)
			if !added[i+1] {
				o.lines = append(o.lines, line)
			}
		}
	}
	upTo(math.MaxInt)
	return o
}

// removed is a file with no secret in the lines that the change takes away. now is what
// the file holds after the change, when that is known. With it the file is put together
// as it was before, because one line alone does not tell a key from code, and a key can
// stand on lines of which the change takes only some.
func (h *hider) removed(ctx context.Context, f change.File, now string, known bool) (change.File, error) {
	if len(f.RemovedLines) == 0 {
		return f, nil
	}
	name, gone := f.Path, f.Status == change.StatusDeleted
	if f.OldPath != "" && !gone {
		name = f.OldPath
	}
	was := asItWas(f, now, known)
	text, lines, of := was.text(), was.removed, was.of
	// Of a file that nobody can read these are only some of its lines.
	partly := !gone && (!known || isInFull(f, now))
	var why error
	switch {
	case partly && hasKey(now) && slices.ContainsFunc(lines, func(l change.RemovedLine) bool {
		return wordly.MatchString(l.Text) && ofKey.MatchString(l.Text)
	}):
		// It can be a line of the key that the file still holds.
		why = errStillHasOne
	case isServiceAccount(text):
		why = errHoldsSecrets
	case partly && (keyBody.MatchString(text) || keyEnd.MatchString(text)):
		// The last line of a key can be too short to look like one.
		why = errStillHasOne
	case f.WasScript || !keepsSecrets(name) || (isEnv(name) && !partly):
	case h.losesOnlySecrets(ctx, was):
		why = errHoldsSecrets
	default:
		// What is more than secrets in it cannot be told from them.
		why = errStillHasOne
	}
	if why != nil {
		if gone {
			return f, why
		}
		// What the file holds now is judged by itself.
		if name == f.Path {
			name += " as it was before"
		}
		h.refuse(name, why)
		f.RemovedLines = nil
		return f, nil
	}
	var numbers []int
	if partly {
		for i := range was.lines {
			numbers = append(numbers, i+1)
		}
	}
	places := len(h.places)
	clean, ok := h.file(ctx, name, text, numbers)
	after := strings.Split(clean, "\n")
	if !ok || len(after) != len(was.lines) {
		return f, errStillHasOne
	}
	for i, n := range of {
		lines[n-1].Text = after[i]
	}
	// The other lines are said where the file is read as it is now.
	said := h.places[places:]
	h.places = h.places[:places]
	for _, p := range said {
		n, at, code, whole := 0, 0, false, false
		for i := p.first - 1; i < p.last; i++ {
			if of[i] == 0 {
				continue
			}
			if n++; n == 1 {
				at = lines[of[i]-1].At
			}
			code = code || !ofKey.MatchString(was.lines[i]) && !strings.Contains(was.lines[i], "-----")
			whole = whole || hidesAll(was.lines[i], after[i])
		}
		switch {
		case n == 0:
			continue
		case p.key:
			// Whatever stands between the two ends of a key is hidden with it, and code there
			// went away unseen.
			p.at, p.held = fmt.Sprintf("%s of %s that the change removes at line %d", countLines(n), f.Path, at), code
		default:
			// With nothing left of a line nobody can say that it was only a value.
			p.at, p.held = fmt.Sprintf("%s:%d (removed)", f.Path, at), whole
		}
		h.places = append(h.places, p)
	}
	f.RemovedLines = lines
	return f, nil
}

// isInFull says of a file with a new name that all its lines count as added. That is how
// one comes that a check reads for the first time, so nobody can tell which of them were
// there before, and the old file cannot be put together. Under its old name a file with
// only new lines has lost all of its old ones, and those are the whole of it.
func isInFull(f change.File, now string) bool {
	added, lines := addedSet(f), splitLines(now)
	for n := range lines {
		if !added[n+1] {
			return false
		}
	}
	return f.Status == change.StatusRenamed && len(lines) > 0
}

// hasKey says that a private key begins or ends in a text.
func hasKey(text string) bool { return keyBlock.MatchString(text) || keyEnd.MatchString(text) }

// hidesAll says that nothing is left of a line, from its start on. A value in quotes or
// behind a name leaves those.
func hidesAll(line, clean string) bool {
	return wordly.MatchString(line) && startsHidden.MatchString(clean) && !wordly.MatchString(marks.ReplaceAllString(clean, ""))
}

func countLines(n int) string {
	if n == 1 {
		return "1 line"
	}
	return fmt.Sprintf("%d lines", n)
}

// path is a path without a secret in it. It is not ok when one is still there.
func (h *hider) path(ctx context.Context, name string) (string, bool) {
	marks, places := len(h.marks), len(h.places)
	clean, ok := h.file(ctx, "", name, nil)
	h.places = h.places[:places]
	if !ok || strings.Contains(clean, "\n") {
		h.forget(marks, places)
		return "", false
	}
	return clean, true
}

// called is what a file is called in the report.
func (h *hider) called(ctx context.Context, name string) string {
	if clean, ok := h.path(ctx, name); ok {
		return clean
	}
	return "a file whose name holds a key"
}

// answer is a text of the model without a secret in it: one that a file held, or
// anything with the shape of a key.
func (h *hider) answer(text string) string {
	secrets := slices.Collect(maps.Keys(h.marks))
	slices.SortFunc(secrets, func(a, b string) int { return len(b) - len(a) })
	for _, s := range secrets {
		if len(s) >= 4 {
			text = strings.ReplaceAll(text, s, h.marks[s])
		}
	}
	return h.known.Mark(text, func(rule, whole string, from, to int) string {
		if modelcall.ByName(rule) {
			return whole[from:to]
		}
		return h.mark(whole[from:to])
	})
}

var (
	// secretFile is a file that holds secrets and nothing to review, by its
	// name. None of these endings is one of source code: whoever writes a change
	// chooses its names, and code must not get past the review by being called .env.js.
	secretFile = regexp.MustCompile(`(?i)^(?:\.env|.*\.env|.*\.(?:pem|key|p12|pfx|jks|keystore|ppk|kdbx)|id_(?:rsa|dsa|ecdsa|ed25519)|\.(?:npmrc|netrc|pgpass|htpasswd|pypirc))$`)
	// envFile is .env for one place: .env.production, .env.acme.
	envFile = regexp.MustCompile(`(?i)^\.env\.`)
)

var (
	// setting is a line NAME=value of such a file, as a shell reads it, and as a value
	// that is only a text: nothing in it is run. Its name can be exported, and only one in
	// capitals can have a space behind it, because a shell would run any other. The value
	// of the rest begins right behind the =, because a shell runs a word after a space.
	setting = regexp.MustCompile("(?m)^[ \\t]*(?:export[ \\t]+)?(?:[A-Za-z_][\\w.-]*=|[A-Z_][A-Z0-9_]*[ \\t]+=[ \\t]*)(" +
		"'[^']*'|\"(?:[^\"\\\\$`]|\\\\[^`$]|\\\\[`$]|\\$[^(\"`\\\\])*\"|(?:[^\\s;|&`()<>'\"$]|\\$[^\\s(;|&`<>'\"])*)[ \\t]*(?:[ \\t]#.*)?\\r?$")
	// plain is a setting whose value nothing can take for more than a text.
	plain = regexp.MustCompile(`^[A-Za-z_][\w.-]*=[\w.:/@+=,%-]*\r?$`)
	// ofSettings are the other files with such lines.
	ofSettings = regexp.MustCompile(`(?i)\.(?:properties|ini)$`)
	// gives is any line that gives something to a name, also when a shell reads more in it
	// than a plain setting. Its value ends with the line.
	gives = regexp.MustCompile(`(?m)^[ \t]*(?:(?:export|set|setenv|declare|local|readonly|typeset)(?:[ \t]+-\w+)*[ \t]+)?["']?([\w.\-\[\]]+)["']?[ \t]*\+?=[ \t]*(.*?)\r?$`)
	// remark is a line without a setting: empty, or a comment.
	remark = regexp.MustCompile(`^\s*(?:#.*)?$`)
	// ofSecret ends a name that is the name of a secret and of nothing about one, so
	// PASSWORD_COMMAND and AUTH_TOKEN_DISABLED are none.
	ofSecret = regexp.MustCompile("(?i)" + secretWords + `(?:[_.-]?(?:key|base|v?\d+))*$`)
	// control is a sign that other programs can take for the end of a line, or that no
	// reader sees.
	control = regexp.MustCompile(`[\x00-\x08\x0a-\x1f\x7f\x{85}\x{2028}\x{2029}]`)
	// ofRule is a word in a name that says that the value turns something on or off.
	ofRule = regexp.MustCompile(`(?i)^(?:(?:allow|skip|disable|enable|require|check|verify)(?:e?d)?|verified|no)$`)
	// secretly is a value that can be a secret: of 8 signs or more, and with none of the
	// signs of a path or an address.
	secretly = regexp.MustCompile(`^[\w+=,%-]{8,}$`)
	// isSwitch is a value that is no secret whatever its name, as in REQUIRE_PASSWORD=false.
	isSwitch = regexp.MustCompile(`(?i)^(?:-?\d{1,3}|true|false|yes|no|[yntf]|on|off|enabled?|disabled?|none|null)$`)
	// harmless are values that are no secret and that a review has to see: numbers
	// with or without a unit, and a few words that settings are made of.
	harmless = regexp.MustCompile(`(?i)^(?:-?\d{1,9}(?:\.\d{1,4})?(?:ms|[smhd]|[kmg]i?b?|%)?|always|never|auto|default|optional|required?|strict|lax|allow|deny|trace|debug|info|warn|warning|error|production|development|staging|test|local|localhost|json|text|http|https)$`)
)

// isEnv says that a file is one of settings for a shell, by its name.
func isEnv(name string) bool {
	base := strings.ToLower(path.Base(name))
	return !change.IsSourceEnding(path.Ext(base)) && (envFile.MatchString(base) || strings.HasSuffix(base, ".env"))
}

// onlySecrets says of a file made to hold secrets that the change wrote nothing but plain
// secrets into it. Then there is nothing to review.
func (h *hider) onlySecrets(ctx context.Context, f change.File) bool {
	return !f.LinesTruncated && !slices.ContainsFunc(f.AddedLines, func(l change.AddedLine) bool {
		return marks.MatchString(l.Text) || (!remark.MatchString(l.Text) && !h.isSecret(ctx, l.Text))
	})
}

// isBroken says that a line has such a sign in it. One \r at its end is only how the file
// ends its lines.
func isBroken(line string) bool { return control.MatchString(strings.TrimSuffix(line, "\r")) }

// isSecret says that a line gives a plain value and nothing else, and that the value is a
// secret: by the name in front of it, or by its shape. Any other setting can turn
// something off, or name something to run.
func (h *hider) isSecret(ctx context.Context, line string) bool {
	if !plain.MatchString(line) {
		return false
	}
	name, value, _ := strings.Cut(strings.TrimSuffix(line, "\r"), "=")
	if value == "" || isSwitch.MatchString(value) {
		return false
	}
	if isNamed(name) && secretly.MatchString(value) {
		return true
	}
	found := false
	h.known.Mark(value, func(rule, whole string, from, to int) string {
		found = found || (rule != "" && !modelcall.ByName(rule) && from == 0 && to == len(whole))
		return whole[from:to]
	})
	return found
}

// isNamed says that a name in a file of settings is the name of a secret and of nothing
// that a secret is needed for.
func isNamed(name string) bool {
	return ofSecret.MatchString(ofPass(name)) && !slices.ContainsFunc(part.FindAllString(name, -1), ofRule.MatchString)
}

// isSettings says that a file is one of settings, by its name.
func isSettings(name string) bool { return isEnv(name) || ofSettings.MatchString(name) }

// settings hides every value of such a file that can be a secret. What is more than a plain
// setting is hidden to the end of its line, a command too: nobody can say where the value
// in it ends.
func settings(s string, hide hiding) string {
	var b strings.Builder
	last := 0
	put := func(name string, from, to int, all bool) {
		v := s[from:to]
		bare := strings.Trim(strings.TrimSpace(v), `"'`)
		if !hasText(v) || isMark.MatchString(v) || (!all && comesFrom(".env", strings.Trim(v, "\""))) ||
			isSwitch.MatchString(bare) || (harmless.MatchString(bare) && !isNamed(name)) {
			return
		}
		b.WriteString(s[last:from] + hide(s, from, to))
		last = to
	}
	plainly := setting.FindAllStringSubmatchIndex(s, -1)
	for _, m := range gives.FindAllStringSubmatchIndex(s, -1) {
		for len(plainly) > 0 && plainly[0][1] < m[0] {
			plainly = plainly[1:]
		}
		name := s[m[2]:m[3]]
		switch {
		case len(plainly) > 0 && plainly[0][0] == m[0]:
			put(name, plainly[0][2], plainly[0][3], false)
		case len(plainly) > 0 && plainly[0][0] < m[0]:
			// It is a line of the value above.
		default:
			put(name, m[4], m[5], true)
		}
	}
	b.WriteString(s[last:])
	return b.String()
}

// keepsSecrets says that a file is made to hold secrets, by its name alone. Nothing with
// an ending of source code counts.
func keepsSecrets(name string) bool {
	base := path.Base(name)
	if change.IsSourceEnding(path.Ext(base)) {
		return false
	}
	return secretFile.MatchString(base) || envFile.MatchString(base)
}

// accountKeys are all the fields of such a file.
var accountKeys = map[string]bool{
	"type": true, "project_id": true, "private_key_id": true, "private_key": true, "client_email": true, "client_id": true, "auth_uri": true,
	"token_uri": true, "auth_provider_x509_cert_url": true, "client_x509_cert_url": true, "universe_domain": true,
}

// isServiceAccount says that a file is the key of a robot user and nothing else: one
// JSON object with the fields of such a file, spelled as it spells them, with texts in
// them and with a private key. A file with anything beside that is cleaned and shown.
func isServiceAccount(content string) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(content), &fields) != nil {
		return false
	}
	texts := map[string]string{}
	for key, raw := range fields {
		var text string
		if !accountKeys[key] || json.Unmarshal(raw, &text) != nil {
			return false
		}
		texts[key] = text
	}
	return texts["type"] == "service_account" && strings.HasPrefix(texts["private_key"], "-----BEGIN ") &&
		strings.Contains(texts["private_key"], "PRIVATE KEY-----")
}

func newHider(known *redact.Redactor) *hider {
	if known == nil {
		known = redact.New()
	}
	return &hider{known: known, marks: map[string]string{}, repeats: map[string]string{}}
}

// place is where something was hidden: one line, with the marks that stand there now, or a
// private key.
type place struct {
	at string
	// first and last are its lines in the file.
	first, last int
	marks       []string
	key         bool
	// held says that the change wrote it, so that a part of the change was not reviewed.
	held bool
	// forged says that a mark stood there before anything was hidden.
	forged bool
	// broken says that the line has a control character in it.
	broken bool
	// known says that a value which the run knows to be a secret stood there.
	known bool
}

// block is a private key in a file: its first line and its last, counted from zero.
type block struct{ first, last int }

var isMark = regexp.MustCompile(`^(?:\[hidden-\d+\]\s*)+$`)

// mark is what stands in the place of a secret, once for each line it stood on.
func (h *hider) mark(secret string) string {
	if isMark.MatchString(secret) {
		return secret
	}
	m, ok := h.marks[secret]
	if !ok {
		m = fmt.Sprintf("[hidden-%d]", len(h.marks)+1)
		h.marks[secret] = m
		h.values = append(h.values, secret)
	}
	return m + strings.Repeat("\n"+m, strings.Count(secret, "\n"))
}

// file is a file without its secrets. It is not ok when a key is still in it, or
// when nobody can say, and then the file must not be shown. numbers are the numbers of
// the lines when the text is some lines of a file and not all of them.
//
// Anybody can write a text on which a rule breaks. That costs this file its review, and
// the report says so. It never costs the others theirs, and the text never goes on as it
// was.
func (h *hider) file(ctx context.Context, name, text string, numbers []int) (clean string, ok bool) {
	defer func() {
		if recover() != nil {
			clean, ok = "", false
		}
	}()
	return h.cleanFile(ctx, name, text, numbers)
}

// cleanFile is file for a text on which no rule breaks.
func (h *hider) cleanFile(ctx context.Context, name, text string, numbers []int) (string, bool) {
	if strings.ContainsRune(text, 0) {
		// Text of two bytes a character, or no text. No rule can read it.
		return "", false
	}
	// exact are the lines on which a value that the run knows was hidden. That comes
	// first, in the text as it was written: a rule can take a part of such a value for all
	// of it, and what is left of it would be known to nobody.
	exact := map[int]bool{}
	judge := &codeReader{name: name, part: numbers != nil}
	clean := h.known.MarkKnown(text, func(_, whole string, from, to int) string {
		first := strings.Count(whole[:from], "\n")
		for i := range strings.Count(whole[from:to], "\n") + 1 {
			exact[first+i] = true
		}
		return h.mark(whole[from:to])
	})
	clean, keys := h.keys(clean)
	keyless := clean
	hide := func(s string, from, to int) string {
		if isRead(name) && isNotice(s, from, to) {
			return s[from:to]
		}
		return h.mark(s[from:to])
	}
	if numbers != nil {
		clean = keyBody.ReplaceAllStringFunc(clean, h.mark)
	}
	if isEnv(name) {
		clean = settings(clean, hide)
	}
	clean = instead(escaped(carried(clean, hide), hide), hide)
	if yaml.MatchString(name) {
		clean = named(blocks(blocks(clean, yamlBlock, hide), pairBelow, hide), hide)
	}
	clean = tuples(clean, judge, hide)
	clean = connected(clean, name, judge, hide)
	clean = handed(clean, judge, hide)
	clean = quoted(clean, judge, hide)
	// This comes last of the three: it ends a text at the first quote in it, and what is
	// behind that quote would be left for the others without its beginning.
	clean = fields(clean, judge, hide)
	if !isRead(name) {
		clean = bare(clean, name, unquoted, hide)
	}
	if makefile.MatchString(name) {
		clean = bare(clean, name, made, hide)
	}
	clean = h.known.Mark(clean, func(rule, whole string, from, to int) string {
		// What begins with a backtick was judged as a quoted text.
		if !modelcall.ByName(rule) || strings.ContainsRune("\"'", rune(whole[from-1])) {
			return hide(whole, from, to)
		}
		if isEnv(name) && whole[from-1] == '\n' && plain.MatchString(whole[from:to]) {
			// API_KEY= has no value, and the setting on the line below was judged by itself.
			return whole[from:to]
		}
		if whole[from] == '`' || strings.HasPrefix(whole[from:to], "[hidden-") || judge.isExpression(whole, from, to) {
			return whole[from:to]
		}
		end := to
		if strings.HasPrefix(whole[to:], "(") {
			end++
		}
		if isCall(name, whole[from:end]) || comesFrom(name, whole[from:to]) || isTerraform(name) && reference.MatchString(isValue.FindString(whole[from:])) {
			return whole[from:to]
		}
		value := from + ends(name, whole[from:to])
		return hide(whole, from, value) + whole[value:to]
	})
	// The finder of committed keys knows shapes that the rules above do not. It is
	// asked for lines, and it is asked again.
	for range 2 {
		found, ok := credentials.Lines(ctx, []byte(clean), name)
		if !ok {
			return "", false
		}
		if len(found) == 0 {
			h.note(name, keyless, clean, keys, exact, numbers)
			return clean, true
		}
		all := strings.Split(clean, "\n")
		for _, n := range found {
			all[n-1] = h.mark(all[n-1])
		}
		clean = strings.Join(all, "\n")
	}
	return "", false
}

// added is a file of which only the added lines are known, without their secrets.
func (h *hider) added(ctx context.Context, f change.File, text string) (change.File, bool) {
	if len(f.AddedLines) == 0 {
		return f, true
	}
	numbers := make([]int, len(f.AddedLines))
	for i, line := range f.AddedLines {
		numbers[i] = line.N
	}
	clean, ok := h.file(ctx, f.Path, text, numbers)
	if !ok {
		return f, false
	}
	f.AddedLines = slices.Clone(f.AddedLines)
	for i, line := range strings.Split(clean, "\n") {
		f.AddedLines[i].Text = line
	}
	return f, true
}

// hold says of the places from the given number on which ones hold the change: those on
// a line that it added, unless nothing that was hidden there can be a secret or code. A
// plain secret in a file of settings is a value and nothing else, so it holds nothing
// either. A line with a mark that the change wrote itself holds it too, because it
// looks like one in which something was hidden. all are the lines of the file as they were
// before anything was hidden, or nothing when only the lines of the change are known.
func (h *hider) hold(ctx context.Context, places int, f change.File, all []string) {
	lines := map[int]string{}
	for _, l := range f.AddedLines {
		lines[l.N] = l.Text
	}
	script := f.Script || f.WasScript
	settings := isSettings(h.real) && !script
	// What stands in a script or in any file that steers a program can do something, so
	// nothing is excused there but a password of letters that opens nothing elsewhere.
	code := isRead(h.real) && !script
	for i := range h.places[places:] {
		p := &h.places[places+i]
		for n := p.first; n <= p.last && !p.held; n++ {
			line, added := lines[n]
			excused := (settings && h.isSecret(ctx, line)) || h.isHarmless(*p, line, code, following(n, lines, all))
			p.held = added && (p.key || !excused)
		}
	}
	for _, l := range f.AddedLines {
		if marks.MatchString(l.Text) {
			h.places = append(h.places, place{at: fmt.Sprintf("%s:%d", f.Path, l.N), first: l.N, last: l.N, forged: true})
		}
	}
}

// following are the next lines of a file, as far as they are known. A line that does not stand
// in the file where the change says it is has none.
func following(n int, added map[int]string, all []string) (out []string) {
	if all != nil {
		if n < 1 || n > len(all) || strings.TrimSuffix(all[n-1], "\r") != strings.TrimSuffix(added[n], "\r") {
			return nil
		}
		return all[n:min(n+mayFollow, len(all))]
	}
	for i := n + 1; i <= n+mayFollow; i++ {
		l, ok := added[i]
		if !ok {
			break
		}
		out = append(out, l)
	}
	return out
}

// isHarmless says that no value hidden on a line has to hold the change. In any file that is
// the password of a database on this machine. In source code it is also the name of a
// variable, given to a name that says that it is one or looked up, what tells a browser when
// to send its credentials, the empty place of an example, the password in user:password@host,
// and the name of a kind of value in a list of words. Whatever is not one of these can be a secret.
func (h *hider) isHarmless(p place, line string, code bool, behind []string) bool {
	if p.known || len(p.marks) == 0 {
		return false
	}
	// One value can stand on a long line many times, and each question reads the line. Of a
	// very long one nobody asks about its words.
	asked, short := map[string]bool{}, len(line) <= 1000
	return !slices.ContainsFunc(p.marks, func(m string) bool {
		if asked[m] {
			return false
		}
		asked[m] = true
		value := h.valueOf(m)
		harmless := short && isOfThisMachine(line, value) && !h.isShaped(value) && endsThere(line, behind) || code && (isVariable(line, value) || isEmptyPlace.MatchString(value) ||
			isExample(line, value) || h.isLookup(line, value) || isSending(line, value) || short && isListed(line, value))
		// Nothing of this hider stands behind the mark, or what goes on over several lines.
		return value == "" || strings.Contains(value, "\n") || !harmless
	})
}

// valueOf is what a mark stands for, or nothing.
func (h *hider) valueOf(m string) string {
	n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(m, "[hidden-"), "]"))
	if err != nil || n < 1 || n > len(h.values) {
		return ""
	}
	return h.values[n-1]
}

// isVariable says that a value is the name of a variable for a secret, and that a line does
// nothing but give it to a name that says so: passwordVariable = "POSTGRES_PASSWORD=".
func isVariable(line, value string) bool {
	if !variableName.MatchString(value) {
		return false
	}
	m := givenTo.FindStringSubmatch(line)
	return m != nil && m[1] == value
}

// isExample says that a password is the one in user:password@host, and in no other address
// of its line. In any other address the word can be a password that somebody chose.
func isExample(line, value string) bool {
	return value == "password" && example.MatchString(line) && !strings.Contains(example.ReplaceAllString(line, ""), ":password@")
}

// onlyShown drops what was hidden on lines that nobody was going to see, from the place
// with the given number on. show has an entry for each line of the file, from 1.
func (h *hider) onlyShown(places int, show []bool) {
	h.places = append(h.places[:places], slices.DeleteFunc(slices.Clone(h.places[places:]), func(p place) bool {
		return !slices.Contains(show[min(p.first, len(show)):min(p.last+1, len(show))], true)
	})...)
}

// moment is how much a hider knew at some time.
type moment struct{ marks, places, unread, withheld int }

func (h *hider) now() moment {
	return moment{len(h.marks), len(h.places), len(h.unread), len(h.withheld)}
}

// back takes back what came since, of files that are not sent after all or that are
// read again in another order.
func (h *hider) back(to moment) {
	h.forget(to.marks, to.places)
	h.unread, h.withheld = h.unread[:to.unread], h.withheld[:to.withheld]
}

// forget takes back what a file added that is not sent after all.
func (h *hider) forget(marks, places int) {
	h.places = h.places[:places]
	for _, secret := range h.values[marks:] {
		delete(h.marks, secret)
	}
	h.values = h.values[:marks]
}

// keys hides each private key from its first line to its last, whatever stands between
// the two, and tells the lines from and to. One without a last line is hidden as far as
// it reads like a key.
func (h *hider) keys(s string) (string, []block) {
	var b strings.Builder
	var found []block
	for at := 0; ; {
		m := keyBlock.FindStringSubmatchIndex(s[at:])
		if m == nil {
			b.WriteString(s[at:])
			return b.String(), found
		}
		from, to := at+m[0], at+m[1]
		end := "-----END " + s[at+m[2]:at+m[3]] + "-----"
		if i := strings.Index(s[from:], end); i >= 0 {
			to = from + i + len(end)
		}
		b.WriteString(s[at:from] + h.mark(s[from:to]))
		first := strings.Count(s[:from], "\n")
		found = append(found, block{first, first + strings.Count(s[from:to], "\n")})
		at = to
	}
}

// note keeps what was hidden: each key, and each line that changed after the keys were
// taken out, also one that holds the end of a key. It goes by what came out and not by
// what hid it, so that no way of hiding can take a line out of the review unseen.
func (h *hider) note(name, before, after string, keys []block, exact map[int]bool, numbers []int) {
	number := func(i int) int {
		if numbers != nil {
			return numbers[i]
		}
		return i + 1
	}
	for _, k := range keys {
		h.places = append(h.places, place{at: fmt.Sprintf("%s of %s from line %d", countLines(k.last-k.first+1), name, number(k.first)), first: number(k.first), last: number(k.last), key: true})
	}
	h.long = h.long || len(keys) > 0
	a, b := strings.Split(before, "\n"), strings.Split(after, "\n")
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] || exact[i] {
			h.learn(a[i], b[i])
			h.places = append(h.places, place{
				at: fmt.Sprintf("%s:%d", name, number(i)), first: number(i), last: number(i), marks: marks.FindAllString(b[i], -1), known: exact[i],
			})
		}
	}
}

var (
	marks  = regexp.MustCompile(`\[hidden-\d+\]`)
	wordly = regexp.MustCompile(`[\pL\pN]`)
	// startsHidden is a line that was hidden from its start on.
	startsHidden = regexp.MustCompile(`^\s*\[hidden-\d+\]`)
)

// refuse names a file that is not shown because of what stands in it.
func (h *hider) refuse(name string, why error) {
	if errors.Is(why, errHoldsSecrets) {
		h.unread = append(h.unread, name)
	} else {
		h.withheld = append(h.withheld, name)
	}
}

// said are the notes for the report. Without them a review of lines that were hidden
// would read as a clean one.
func (h *hider) said() (out []string) {
	if len(h.unread) > 0 {
		out = append(out, fmt.Sprintf("files made to hold secrets are not shown to the code reviewer's model, "+
			"so these were not reviewed: %s", strings.Join(h.unread, ", ")))
	}
	if len(h.withheld) > 0 {
		out = append(out, fmt.Sprintf("a key in a changed file could not be taken out, so the code reviewer's model "+
			"was not shown these and they were not reviewed: %s", strings.Join(h.withheld, ", ")))
	}
	var values, keys, held, forged, broken []string
	hidden := map[string]bool{}
	for _, p := range h.places {
		switch {
		case p.broken:
			broken = append(broken, p.at)
		case p.forged:
			forged = append(forged, p.at)
		case p.held:
			held = append(held, p.at)
		case p.key:
			keys = append(keys, p.at)
		default:
			values = append(values, p.at)
			for _, m := range p.marks {
				hidden[m] = true
			}
		}
	}
	if len(values) > 0 {
		what := "1 value that looks like a secret was"
		if n := len(hidden); n != 1 {
			what = fmt.Sprintf("%d values that look like secrets were", n)
		}
		out = append(out, what+" hidden from the code reviewer's model, at "+some(values, "lines")+
			". It could not judge what depends on them")
	}
	if len(keys) > 0 {
		were := "were"
		if len(keys) == 1 && strings.HasPrefix(keys[0], "1 line ") {
			were = "was"
		}
		out = append(out, fmt.Sprintf("%s %s hidden as a key and %s not reviewed", some(keys, "keys"), were, were))
	}
	if len(held) > 0 {
		out = append(out, "these lines of the change could not be reviewed, because a value that can be a secret was hidden in them: "+some(held, "places"))
	}
	if len(forged) > 0 {
		out = append(out, "these places of the change contain a mark such as [hidden-1], which the code reviewer writes where it "+
			"hides a secret, so they could not be reviewed: "+some(forged, "places"))
	}
	if len(broken) > 0 {
		out = append(out, "these lines of the change contain a control character, so one line can be two for another program "+
			"and they could not be reviewed: "+some(broken, "lines"))
	}
	return out
}

var (
	// variableName is the name of a variable for a secret, also with the sign that gives it
	// a value, and givenTo is a line that does nothing but give a name one text.
	variableName = regexp.MustCompile(`^[A-Z]+(?:_[A-Z]+)*_(?:PASSWORD|PASSWD|SECRET|TOKEN|KEY)=?$`)
	givenTo      = regexp.MustCompile(`^\s*(?:(?:export|const|var|let|final|static)\s+)*(?:\w*(?:Variable|Var|Env)|\w+_(?:VARIABLE|VAR|ENV|variable|var|env))\s*:?=\s*["'\x60]([^"'\x60]*)["'\x60][;,]?\s*$`)
	// isEmptyPlace is what an example has in the place of a value.
	isEmptyPlace = regexp.MustCompile(`^(?:\.{3}|\*{3}|x{5,}|%s)$`)
	// example is an address that says what stands where.
	example = regexp.MustCompile(`://user(?:name)?:password@host(?:name)?\b(?:[^.\w-]|$)`)
)

func some(places []string, what string) string {
	const most = 5
	where := strings.Join(places[:min(len(places), most)], ", ")
	if more := len(places) - most; more > 0 {
		where += fmt.Sprintf(" and %d more %s", more, what)
	}
	return where
}

var (
	// keyBlock is a private key as far as it reads like one, as text or written into
	// strings, with the lines behind its first that describe it.
	keyBlock = regexp.MustCompile("-----BEGIN ([A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?)-----(?:(?:\\\\[nr]|\\s)+[A-Z][A-Za-z-]*: [^\\\\\\n]*)*(?:(?:\\\\[nr]|[\\s\"'`+,])*[A-Za-z0-9+/=]{16,})*(?:(?:\\\\[nr]|[\\s\"'`+,])*-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----)?")
	// keyBody is a line of one, where the line that says what it is can be missing.
	keyBody = regexp.MustCompile("(?m)^[ \\t\"'`+]*[A-Za-z0-9+/]{48,}={0,2}(?:\\\\[nr]|[\"'`+,; \\t])*$")

	// text is a quoted text. Of one in backticks or in three quotes it is only the start,
	// which for three is an empty text in two, because that can go on over many lines. The
	// end of it is found by long and inside.
	// Letters before it say how to read it, as in b"..." and f"...".
	text = "([bcfru$@]{0,2})(\"(?:[^\"\\\\\\n]|\\\\.)*\"|'(?:[^'\\\\\\n]|\\\\.)*'|`)"
	// secretWords are what a secret is called.
	secretWords = `(password|passwd|pwd|passphrase|pass|secret|token|api[_-]?key|private[_-]?key|access[_-]?key|credentials?)`
	secretWord  = regexp.MustCompile("(?i)" + secretWords)
	// passes are the places of pass, which is such a word only as a whole part of a name.
	passes = regexp.MustCompile(`(?i)pass(?:word|wd|phrase)?`)
	// part is one word of a name, and about is one that says that the name is about a
	// secret and holds none: PASSWORD_MIN_LENGTH, tokenType.
	part   = regexp.MustCompile(`[A-Z]?[a-z]+|[A-Z]+`)
	choice = regexp.MustCompile("^[\"'`]\\s+:")
	isPart = regexp.MustCompile(`^[\w.-]$`)
	about  = regexp.MustCompile(`(?i)^(?:length|min|max|policy|field|label|placeholder|hint|reset|expires|count|type|name|url|uri|endpoint|ref|path|id|regex|error|through)s?$`)
	// assigned is a text given to something that is named like a secret: with an
	// equals sign, a colon, an arrow or a comparison, and with a type between.
	assigned = regexp.MustCompile("(?i)" + secretWords + "([\\w.-]*)(?:[\"'`\\])]*\\s*(?::\\s*[\\w.<>|&\\[\\]? ]{1,40}\\s*=|=>|:=|[=!]==?|=|:)|" + typed + ")\\s*" + text)
	// passed is a password handed to a function that has it in its name, or after
	// its own name, which can go on in capitals, as that of a variable does.
	passed = regexp.MustCompile("(?i)(password|passwd|pwd|passphrase|pass|secret)(?:\\(|((?-i:[A-Z0-9_]*))[\"'`]\\s*,)\\s*" + text)
	// granted is a password in SQL, where only a space stands before it.
	granted = regexp.MustCompile("(?i)\\b(password|identified\\s+by(?:\\s+password)?)()()\\s+('(?:[^'\\n]|'')*'|\"[^\"\\n]*\")")
	// joined is what stands between two texts that code puts together.
	joined = regexp.MustCompile("^[\"`]?\\s*(?:[+.]|\\|\\|)\\s")
	// unquoted is a value without quotes behind the name of a secret.
	unquoted = regexp.MustCompile("(?i)([\\w.-]*(password|passwd|pwd|passphrase|pass|secret)([\\w.-]*))[\"']?[ \\t]*(?:=>|:=|:|=)[ \\t]*([^\\s=:>~\"'`][^\\s]*)")
	// variable is a value that comes from elsewhere, or from a command.
	variable = regexp.MustCompile(`^(?:\$[A-Z_][A-Z0-9_]*|\$\{\w+(?::-)?\}|\$\{\{[^}]*\}\}|\{\{[^}]*\}\}|\$\(.*|\$\w+->.*)$`)
	// ofLines are the endings of files in which a value goes on to the end of its line.
	ofLines = regexp.MustCompile(`(?i)(?:\.(?:ya?ml|ini|cfg|conf|properties)|(?:^|/)\.env[^/]*|\.env)$`)
	// scalar is what YAML puts before a value that stands on the lines below.
	scalar = regexp.MustCompile(`^[|>][-+0-9]*$`)
	// whole is any part that is put in and ends where it seems to.
	whole = regexp.MustCompile(`\$\{[^{}]*\}`)

	// ordinary are texts that such a name has when it holds no secret: the kind of a
	// field, or the name of another one.
	ordinary = regexp.MustCompile(`(?i)^(?:|password|passwd|secret|token|bearer|basic|string|text|hidden|none|null|undefined|inherit|warn|fail|ignore|true|false|(?:current|new|confirm)[_-]?password|(?:access|refresh|id|auth|csrf)[_-]?token|api[_-]?key|client[_-]?secret)$`)
	// insertion is a place where a text gets a value from elsewhere, in every language.
	insertion = regexp.MustCompile(`^(?:\$\{[\w.-]+(?::[-?])?\}|\$?\{\{[^{}]*\}\}|\$[A-Z_][A-Z0-9_]*|\{\}|%[a-z])$`)
	// expands are the files in which $name in double quotes is a variable, however it is
	// written. Everywhere else "$ecret1" is a text.
	expands = regexp.MustCompile(`(?i)(?:\.(?:sh|bash|zsh|ps1|php|pl|kts?|scala|dart|groovy|gradle)|(?:^|/)(?:dockerfile|containerfile|makefile|justfile|jenkinsfile)[^/]*)$`)
	// isKey is what follows a text that names a field, and noDefault is the end of
	// ${A_SECRET:-}, in which nothing stands for a value that is missing.
	isKey     = regexp.MustCompile(`^\s*:`)
	noDefault = regexp.MustCompile(`^[-+?]\}`)
	dollar    = regexp.MustCompile(`^\$\w+$`)
	// filled is a text such as f"{password}" that is all put in.
	filled = regexp.MustCompile("^\\{[^{}\"'`]*\\}$")
)

// ofPass is a text of the same length in which pass stands only where it is a whole part of
// a name, as in DB_PASS and dbPass. It is another word in passed, bypass and compass.
func ofPass(s string) string {
	letter := func(at int) (is, small bool) {
		if at < 0 || at >= len(s) {
			return false, false
		}
		small = s[at] >= 'a' && s[at] <= 'z'
		return small || (s[at] >= 'A' && s[at] <= 'Z'), small
	}
	var b strings.Builder
	last := 0
	for _, m := range passes.FindAllStringIndex(s, -1) {
		if m[1]-m[0] != len("pass") {
			continue
		}
		before, low := letter(m[0] - 1)
		behind, lower := letter(m[1])
		_, first := letter(m[0])
		_, end := letter(m[1] - 1)
		if (!before || (low && !first)) && (!behind || (!lower && end)) {
			continue
		}
		b.WriteString(s[last:m[0]] + "p_ss")
		last = m[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

// holds says that a name with a word of a secret in it is the name of one, and which
// word that is: the last. rest is what follows the first.
func holds(word, rest string) (string, bool) {
	if all := secretWord.FindAllStringIndex(rest, -1); len(all) > 0 {
		last := all[len(all)-1]
		word, rest = rest[last[0]:last[1]], rest[last[1]:]
	}
	return word, !slices.ContainsFunc(part.FindAllString(rest, -1), about.MatchString)
}

// hiding writes a mark in the place of a part of a text.
type hiding = func(s string, from, to int) string

var (
	// shell are the files that a shell reads, and commands those in which a text in
	// backticks is a command.
	shell    = regexp.MustCompile(`(?i)(?:\.(?:sh|bash|zsh|ksh|fish)|(?:^|/)(?:dockerfile|containerfile|makefile|justfile)[^/]*|(?:^|/)[^/.]+)$`)
	commands = regexp.MustCompile(`(?i)\.(?:php|phtml|pl|pm|rb|rake|r|ex|exs|jl)$`)

	// call is the start of a call.
	call = regexp.MustCompile(`^(?:await\s+|new\s+)?[A-Za-z_$\\][\w.$:>?\\-]*\(`)
	// answer is a call with nothing but names, put into a text.
	answer = regexp.MustCompile(`^\$\{[\w.]+\([\w., ]*\)\}$`)

	// given is a name of a secret with the sign that gives it something, and right is what
	// a call or a command starts with behind it.
	given = "(?i)" + secretWords + "([\\w.-]*)(?:[\"'`\\])]*\\s*(?::[ \\t]*[\\w.<>|&\\[\\]? ]{1,40}\\s*=|=>|:=|[=!]==?|=|:)|" + typed + ")[ \\t]*"
	right = regexp.MustCompile(given + "[\"]?((?:await\\s+|new\\s+)?(?:\\[\\w*\\]|[&*!])*(?-i:[A-Za-z_$\\\\])[\\w.$:>?\\\\-]*\\(|[^\\s\"'`()]*(?:\\$\\(|`))")
	// literal is a quoted text in a call, or the start of one that can have many lines.
	literal = regexp.MustCompile("\"(?:[^\"\\\\\\n]|\\\\.)*\"|'(?:[^'\\\\\\n]|\\\\.)*'|`")
	// program is what a command starts with. putIn are the variables, marks and quotes that
	// a command can have behind it, and unclear is what can have a bracket in it that ends
	// nothing: a comment, a case and a text on the lines below.
	program = regexp.MustCompile(`^\s*[\w./-]+(?:\s+|$)`)
	putIn   = regexp.MustCompile(`\$\w+|\$\{\w+\}|\[hidden-\d+\]|["\s]`)
	unclear = regexp.MustCompile(`(?m)(?:^|\s)#|(?:^|[^<])<<[^<]|\bcase\b`)
	// encoding is the name of a way to write a value.
	encoding = regexp.MustCompile(`(?i)^(?:hex|base64(?:url)?|utf-?8|ascii|latin1|binary|sha-?(?:1|256|384|512)|md5)$`)

	// connection is a password in a list of settings such as Server=x;Uid=y;Pwd=z.
	connection = regexp.MustCompile("(?i)\\b(password|pwd)[ \\t]*=[ \\t]*([^;\"'`\\s]+)")
	before     = regexp.MustCompile("[\\w ]+=[^;\"'`\\n]*;[ \\t]*$")
	behind     = regexp.MustCompile(`^;[ \t]*\w[\w ]*=`)
	slot       = regexp.MustCompile(`^(?:\{[\w.]*\}|%[a-z])$`)
	// folder is what the variable of a shell for its own place holds.
	folder = regexp.MustCompile("^[\"']?(?:[/.~$%`]|[A-Za-z]:[\\\\/])")
)

// isCall says that a value without quotes starts with a call, in a language that has them.
func isCall(name, value string) bool {
	return change.IsSourceEnding(path.Ext(name)) && !shell.MatchString(name) && call.MatchString(value)
}

// ends is where a value without quotes ends. A shell runs what stands behind an &.
func ends(name, value string) int {
	if n := strings.IndexByte(value, '&'); n > 0 && shell.MatchString(name) {
		return n
	}
	return len(value)
}

// comesFrom says that a value without quotes is none: a variable, or a command.
func comesFrom(name, value string) bool {
	bare := strings.TrimRight(value, ",;)\"'`")
	if isTerraform(name) && reference.MatchString(bare) {
		return true
	}
	return variable.MatchString(bare) || answer.MatchString(bare) || insertion.MatchString(value) || (expands.MatchString(name) && dollar.MatchString(bare))
}

// connected hides a password in a list of settings in one text.
func connected(s, name string, judge *codeReader, hide hiding) string {
	if !canStand(connection, s) {
		return s
	}
	var b strings.Builder
	last := 0
	for _, m := range connection.FindAllStringSubmatchIndex(s, -1) {
		from, to := m[4], m[5]
		value := s[from:to]
		if (!isBehind(s, m[0]) && !behind.MatchString(s[to:])) || (isRead(name) && !judge.inText(s, from)) || isFolder(s[m[2]:m[3]], value) ||
			comesFrom(name, value) || slot.MatchString(value) || ordinary.MatchString(value) || isMark.MatchString(value) || isCall(name, value) {
			continue
		}
		b.WriteString(s[last:from])
		b.WriteString(hide(s, from, to))
		last = to
	}
	b.WriteString(s[last:])
	return b.String()
}

// isBehind says that a setting ends right in front of a place, as Server=x; does. Only that
// one is read, because a line can be very long.
func isBehind(s string, at int) bool {
	end := len(strings.TrimRight(s[:at], " \t"))
	if end == 0 || s[end-1] != ';' {
		return false
	}
	return before.MatchString(s[strings.LastIndexAny(s[:end-1], ";\n")+1 : at])
}

// isFolder says that a value is the place where a shell stands. Only its own two names
// for that count, because pwd is what a password is called in a connection.
func isFolder(name, value string) bool {
	return (name == "PWD" || name == "OLDPWD") && folder.MatchString(value)
}

// handed hides the texts in a call or a command whose answer is given to something that
// is named like a secret. The call stays, because it runs.
func handed(s string, judge *codeReader, hide hiding) string {
	if !canStand(right, s) {
		return s
	}
	var b strings.Builder
	last := 0
	names := ofPass(s)
	for _, m := range right.FindAllStringSubmatchIndex(names, -1) {
		_, is := holds(names[m[2]:m[3]], names[m[4]:m[5]])
		from := m[6]
		if from < last || !is || isAside(s[m[5]:from]) {
			continue
		}
		// Letters can stand before a command.
		at := m[7] - 1
		if s[at] == '(' {
			at--
		}
		if judge.isCommand(s, at) {
			b.WriteString(s[last:at])
			last = judge.command(&b, s, at, at > 0 && s[at-1] == '"', hide)
			continue
		}
		if s[m[7]-1] == '`' {
			continue
		}
		b.WriteString(s[last:from])
		put, end := hide, judge.statement(s, from)
		if isRead(judge.name) && makesPattern.MatchString(s[from:m[7]]) && strings.Contains(s[from:end], "(?") {
			put = func(s string, from, to int) string {
				if isOpenCode(s[from:to]) && !wordInQuotes.MatchString(s[from:to]) {
					return s[from:to]
				}
				return hide(s, from, to)
			}
		}
		last = judge.literals(&b, s, from, end, put)
	}
	b.WriteString(s[last:])
	return b.String()
}

// isCommand says that a command starts at a place, whose answer is put there: with a
// backtick in some languages, and with $( in every text and file but the code of a
// language in which that is a call.
func (c *codeReader) isCommand(s string, at int) bool {
	if s[at] == '`' {
		return shell.MatchString(c.name) || commands.MatchString(c.name)
	}
	return strings.HasPrefix(s[at:], "$(") && (!isRead(c.name) || c.inText(s, at))
}

// command writes a command without what it is given, and says where the code goes on. The
// name of the program stays, because it runs, and so do variables. Everything else can be
// a secret, with quotes or without. Where nobody can say where the command ends, all that
// follows is hidden. So is what stands right behind it, as in $(id)-more. inQuotes says
// that it stands in a text in double quotes.
func (c *codeReader) command(b *strings.Builder, s string, at int, inQuotes bool, hide hiding) int {
	from := at + 1
	if s[at] == '$' {
		from++
	}
	to, ok := commandEnd(s, at)
	if !ok || (c.part && strings.Contains(s[at:to], "\n")) {
		to, ok = len(s), false
	}
	b.WriteString(s[at:from])
	inside := s[from:to]
	if ok {
		n := len(program.FindString(s[from:to]))
		b.WriteString(s[from : from+n])
		from += n
	}
	if ok && printed.MatchString(inside) {
		b.WriteString(s[from:to])
	} else {
		without(b, s, from, to, hide)
	}
	if !ok {
		return to
	}
	b.WriteString(s[to : to+1])
	from = to + 1
	line, _, _ := strings.Cut(s[from:], "\n")
	end := 0
	if inQuotes {
		end = strings.IndexByte(line, '"') + 1
	}
	if n := strings.IndexAny(line[end:], " \t;&|)"); n >= 0 && (end > 0 || !inQuotes) {
		end += n
	} else {
		end = len(line)
	}
	for i := from; i < from+end; i++ {
		if (s[i] == '`' || s[i] == '$') && c.isCommand(s, i) {
			without(b, s, from, i, hide)
			return c.command(b, s, i, inQuotes, hide)
		}
	}
	if strings.ContainsAny(strings.Trim(line[:end], "\""), "\"'") {
		// A text can have a space in it.
		end = len(line)
	}
	without(b, s, from, from+end, hide)
	return from + end
}

// without writes a part of a command, and a mark in its place when more than variables is
// in it. In single quotes nothing is a variable.
func without(b *strings.Builder, s string, from, to int, hide hiding) {
	part := s[from:to]
	left := putIn.ReplaceAllString(part, "")
	if strings.Contains(part, "'") {
		left = marks.ReplaceAllString(part, "")
	}
	if hasText(left) {
		part = hide(s, from, to)
	}
	b.WriteString(part)
}

// commandEnd is where a command ends. It is not ok when nobody can say so for certain: the
// brackets have to end it at the same place with those in quotes and without them.
func commandEnd(s string, at int) (int, bool) {
	if s[at] == '`' {
		end := tick(s, at+1, false)
		return end, end >= 0
	}
	all, code, end := 0, 0, -1
	quote := byte(0)
	for i := at + 1; i < len(s); i++ {
		change := 0
		switch s[i] {
		case '(':
			change = 1
		case ')':
			change = -1
		}
		escaped := s[i-1] == '\\' && quote != '\'' && (len(s[:i])-len(strings.TrimRight(s[:i], "\\")))%2 == 1
		all += change
		switch {
		case escaped:
		case quote != 0:
			if s[i] == quote {
				quote = 0
			}
		case s[i] == '"' || s[i] == '\'':
			quote = s[i]
		default:
			code += change
		}
		if all == 0 && end < 0 {
			end = i
		}
		if code == 0 {
			return i, end == i && !unclear.MatchString(s[at:i])
		}
	}
	return len(s), false
}

// statement is the end of what starts with a call: the end of its line, or the sign that
// ends it. Within brackets it goes on, as far as a call reasonably does, but not into a
// block or an object, in which each part has a name of its own.
func (c *codeReader) statement(s string, from int) int {
	const most = 600
	depth := 0
	i := from
	for ; i < min(len(s), from+most); i++ {
		switch s[i] {
		case '"', '\'', '`':
			// The last text can end behind that, and it counts as a whole.
			if m := literal.FindStringIndex(s[i:]); m != nil && m[0] == 0 {
				_, _, end := c.inside(s, i)
				i = end - 1
			}
		case '{':
			if i == from || s[i-1] != '$' {
				return i
			}
			depth++
		case '(', '[':
			depth++
		case ')', ']', '}':
			if depth--; depth < 0 {
				return i
			}
		case ';', ',', '\n':
			if depth == 0 {
				return i
			}
		}
	}
	return i
}

// literals writes a part of the code without the quoted texts in it that can be a secret.
// How a text looks says nothing: only an exact word that is never a secret stays. It says
// where the code goes on, because a command can end behind the part.
func (c *codeReader) literals(b *strings.Builder, s string, from, to int, hide hiding) int {
	for next := from; ; {
		m := literal.FindStringIndex(s[next:to])
		if m == nil {
			break
		}
		start := next + m[0]
		at, end, behind := c.inside(s, start)
		at, end, next = min(at, to), min(end, to), min(behind, to)
		value := s[at:end]
		if s[start] == '`' && c.isCommand(s, start) {
			b.WriteString(s[from:start])
			from = c.command(b, s, start, false, hide)
			next, to = from, max(from, to)
			continue
		}
		if ordinary.MatchString(strings.TrimRight(value, ": ")) || encoding.MatchString(value) || isMark.MatchString(value) || !hasText(value) ||
			isPutIn(value, c.name, "", s[at-1:at]) {
			continue
		}
		b.WriteString(s[from:at])
		from = end
		if s[start] == '`' && strings.Contains(value, "${") {
			from = c.around(b, s, at, end, hide)
			next, to = max(next, from), max(from, to)
			continue
		}
		b.WriteString(hide(s, at, end))
	}
	b.WriteString(s[from:to])
	return to
}

// hasText says that a text has a letter or a digit in it, or enough signs for a password.
func hasText(s string) bool { return wordly.MatchString(s) || len(strings.TrimSpace(s)) >= 4 }

// inside is what stands between the quotes of the text that starts at a place, and where the
// code goes on behind it. Of three quotes in a row both have to be certain, that a text
// starts there and where it ends. Else everything that follows counts as inside.
func (c *codeReader) inside(s string, start int) (from, to, behind int) {
	q := s[start]
	if q == '`' {
		to = tick(s, start+1, isRaw(c.name))
		if to < 0 {
			to = long(s, start+1, isRaw(c.name))
		}
		return start + 1, to, min(to+1, len(s))
	}
	// In SQL two quotes in a text are one that belongs to it.
	if isLong(s, start) && !strings.EqualFold(path.Ext(c.name), ".sql") {
		end, ok := longEnd(s, start)
		if !ok || !c.opens(s, start) || (c.part && strings.Contains(s[start:end], "\n")) {
			return min(start+3, len(s)), len(s), len(s)
		}
		return start + 3, end - 3, end
	}
	for i := start + 1; i < len(s) && s[i] != '\n'; i++ {
		switch {
		case s[i] == '\\':
			i++
		case s[i] == q && i+1 < len(s) && s[i+1] == q:
			// The text goes on behind them, here and in a shell.
			i++
		case s[i] == q:
			return start + 1, i, i + 1
		}
	}
	line, _, _ := strings.Cut(s[start+1:], "\n")
	return start + 1, start + 1 + len(line), start + 1 + len(line)
}

// isLong says that three quotes stand at a place.
func isLong(s string, at int) bool {
	return strings.HasPrefix(s[at:], `"""`) || strings.HasPrefix(s[at:], single3)
}

// longEnd is behind the three quotes that end a text which starts with three. It is not ok
// when they are missing, when more than three start it, or when a backslash stands before
// three others, because that means something in one language and nothing in the next.
func longEnd(s string, start int) (int, bool) {
	q := s[start : start+3]
	if strings.HasPrefix(s[start+3:], q[:1]) {
		return len(s), false
	}
	for i := start + 3; i < len(s); i++ {
		if s[i] == '\\' {
			i++
			if strings.HasPrefix(s[min(i, len(s)):], q) {
				return len(s), false
			}
			continue
		}
		if strings.HasPrefix(s[i:], q) {
			for i += 3; i < len(s) && s[i] == q[0]; i++ {
			}
			return i, true
		}
	}
	return len(s), false
}

// opens says that three quotes for certain start a text and end none.
func (c *codeReader) opens(s string, at int) bool {
	if !isRead(c.name) || c.part {
		return strings.Count(s[:at], s[at:at+3])%2 == 0
	}
	c.inText(s, at)
	i, _ := slices.BinarySearchFunc(c.spans, at, func(span [2]int, at int) int { return span[1] - at - 1 })
	return i < len(c.spans) && c.spans[i][0] == at
}

// isPutIn says that a quoted text is only the place of a value from elsewhere.
func isPutIn(value, name, letters, quote string) bool {
	return insertion.MatchString(value) || (strings.ContainsAny(letters, "fF$") && filled.MatchString(value)) ||
		(quote == `"` && expands.MatchString(name) && dollar.MatchString(value))
}

// quoted hides what stands in quotes behind a name of a secret. The redactor's own
// rules need twelve characters and no sign, which is right for a log, and lets
// "hunter2" and "P@ss, word" through.
func quoted(s string, judge *codeReader, hide hiding) string {
	name := judge.name
	for _, re := range []*regexp.Regexp{assigned, passed, granted, defined, orElse, setter, setNamed, namedField} {
		if !canStand(re, s) {
			continue
		}
		var b strings.Builder
		last, names := 0, ofPass(s)
		for at := 0; ; {
			m := re.FindStringSubmatchIndex(names[at:])
			if m == nil {
				break
			}
			for i := range m {
				if m[i] >= 0 {
					m[i] += at
				}
			}
			// Whatever is left as it is can have a secret inside.
			at = m[8] + 1
			if re == assigned && isOfList(s, m[8], isRaw(name)) {
				continue
			}
			if judge.closes(s, m[8]) {
				// This backtick is the end of a text, and what follows it is code.
				continue
			}
			rest := ""
			if m[4] >= 0 {
				rest = names[m[4]:m[5]]
			}
			called, is := holds(names[m[2]:m[3]], rest)
			is = is && (m[4] < 0 || !isAside(s[m[5]:m[8]]))
			if strings.EqualFold(called, "pass") {
				alone := m[2] == 0 || !isPart.MatchString(s[m[2]-1:m[2]])
				if re == passed && (alone || s[m[3]] == '(') || re == assigned && alone && choice.MatchString(s[m[3]:]) {
					// noPass("a word"), "pass", "fail" and ok ? "pass" : "fail" are about a test.
					continue
				}
			}
			start := m[8]
			from, to, next := judge.inside(s, start)
			if re == granted {
				// Two quotes in it are one that belongs to it.
				from, to, next = start+1, m[9]-1, m[9]
			}
			if from < last || !is {
				continue
			}
			ticks := s[start] == '`'
			if ticks {
				to = long(s, from, isRaw(name))
			}
			value := s[from:to]
			if (re == passed && isKey.MatchString(s[next:])) || ordinary.MatchString(value) || isPutIn(value, name, s[m[6]:m[7]], s[start:from]) || isMark.MatchString(strings.TrimSpace(value)) ||
				(re == granted && isCode(called, s[start:to])) {
				continue
			}
			if ticks && judge.isCommand(s, start) || s[start] == '"' && !isRead(name) && value != "" &&
				(strings.HasPrefix(value, "$(") || (value[0] == '`' && shell.MatchString(name))) {
				first := start
				if !ticks {
					first = from
				}
				b.WriteString(s[last:first])
				last = judge.command(&b, s, first, !ticks, hide)
				at = last
				continue
			}
			if isRead(name) && (label.MatchString(value) || strings.HasSuffix(rest, "SQL") && isOpenSQL(value)) {
				continue
			}
			b.WriteString(s[last:from])
			last, at = to, max(at, to)
			if strings.Contains(value, "${") && (ticks || (s[start] == '"' && expands.MatchString(name) && !shell.MatchString(name))) {
				if ticks && strings.Contains(whole.ReplaceAllString(value, ""), "${") {
					// The first backtick did not end it, and the last one of the line does.
					line, _, _ := strings.Cut(s[to:], "\n")
					last = to + max(strings.LastIndexByte(line, '`'), 0)
					at = last
					b.WriteString(hide(s, from, last))
					continue
				}
				last = judge.around(&b, s, from, last, hide)
				at = max(at, last)
				continue
			}
			b.WriteString(hide(s, from, to))
		}
		b.WriteString(s[last:])
		s = b.String()
	}
	return s
}

// isCode says that what looks like a password in SQL is none: a word in a sentence with
// double quotes behind it, or the place where code puts one in.
func isCode(called, text string) bool {
	return (text[0] == '"' && strings.EqualFold(called, "password")) || joined.MatchString(text[1:]) ||
		(strings.HasPrefix(text[1:], "${") && !strings.Contains(text, "}"))
}

// around hides a text and leaves the code that is put into it, without the texts in that.
// Where nobody can say where such code ends, all of it is hidden. It says where the code
// goes on, as literals does.
func (c *codeReader) around(b *strings.Builder, s string, from, to int, hide hiding) int {
	if strings.Contains(whole.ReplaceAllString(s[from:to], ""), "${") {
		b.WriteString(hide(s, from, to))
		return to
	}
	at := from
	for _, m := range append(whole.FindAllStringIndex(s[from:to], -1), []int{to - from, to - from}) {
		if from+m[0] < at {
			continue
		}
		if part := s[at : from+m[0]]; hasText(part) {
			part = hide(s, at, from+m[0])
			b.WriteString(part)
		} else {
			b.WriteString(part)
		}
		at = c.literals(b, s, from+m[0], from+m[1], hide)
	}
	return at
}

// bare hides a value without quotes, in a file where that can be a text.
func bare(s, name string, re *regexp.Regexp, hide hiding) string {
	// Of a longer line all that follows is hidden, because each value would be read up to
	// the end of the line.
	const most = 10_000
	var b strings.Builder
	last := 0
	names := ofPass(s)
	for _, m := range re.FindAllStringSubmatchIndex(names, -1) {
		from, to := m[8], m[9]
		if _, is := holds(names[m[4]:m[5]], names[m[6]:m[7]]); from < last || !is {
			continue
		}
		line := to + len(s[to:])
		if n := strings.IndexByte(s[to:], '\n'); n >= 0 {
			line = to + n
		}
		if line-from > most && ofLines.MatchString(name) {
			b.WriteString(s[last:from] + hide(s, from, line))
			last = line
			continue
		}
		if ofLines.MatchString(name) {
			to = line
			if n := strings.Index(s[from:to], " #"); n >= 0 {
				to = from + n
			}
			to = from + len(strings.TrimRight(s[from:to], " \t\r"))
			if scalar.MatchString(s[from:to]) {
				from, to = below(s, m[0], line)
			}
		}
		to = from + ends(name, s[from:to])
		value := s[from:to]
		if isSettings(name) && isSwitch.MatchString(value) || isEnv(name) && gives.MatchString(s[strings.LastIndexByte(s[:m[0]], '\n')+1:line]) {
			// Of a .env, each such line was judged by itself.
			continue
		}
		plain := strings.Trim(value, ",;(){}[]!?`")
		if isFolder(s[m[2]:m[3]], value) || plain == "" || strings.HasPrefix(value, `{"`) || noDefault.MatchString(value) ||
			ordinary.MatchString(plain) || comesFrom(name, value) || isCall(name, value) || strings.HasPrefix(value, "[hidden-") {
			continue
		}
		b.WriteString(s[last:from])
		b.WriteString(hide(s, from, to))
		last = to
	}
	b.WriteString(s[last:])
	return b.String()
}

// below are the lines of YAML under a line, as far as they stand further in than it.
func below(s string, at, line int) (int, int) {
	indent := func(l string) int { return len(l) - len(strings.TrimLeft(l, " ")) }
	own := indent(s[strings.LastIndexByte(s[:at], '\n')+1:])
	from := min(line+1, len(s))
	to := from
	for l := range strings.SplitAfterSeq(s[from:], "\n") {
		if strings.TrimSpace(l) != "" && indent(l) <= own {
			break
		}
		to += len(l)
	}
	return from, from + len(strings.TrimRight(s[from:to], " \t\r\n"))
}

// long is the end of a text in backticks, which can go on over many lines, but no more
// of them than a secret has. With no end, it is the end of the first line with something
// on it.
func long(s string, from int, raw bool) int {
	const most = 40
	end := tick(s, from, raw)
	if end < 0 {
		from += len(s[from:]) - len(strings.TrimLeft(s[from:], " \t\r\n"))
		if n := strings.IndexByte(s[from:], '\n'); n >= 0 {
			return from + n
		}
		return len(s)
	}
	if parts := strings.SplitAfterN(s[from:end], "\n", most+1); len(parts) > most {
		end -= len(parts[most]) + 1
	}
	return end
}

// tick is where a text in backticks ends, or -1. raw says that a backslash is a sign
// like any other there, and else it takes the next one with it.
func tick(s string, from int, raw bool) int {
	for i := from; i < len(s); i++ {
		if s[i] == '`' {
			return i
		}
		if s[i] == '\\' && !raw {
			i++
		}
	}
	return -1
}

// isRaw says that a backslash means nothing between backticks, as in Go.
func isRaw(name string) bool { return strings.EqualFold(path.Ext(name), ".go") }

// isRead says that this package knows all comments and texts of a language. Where it
// does not, what stands behind a name of a secret is taken for one.
func isRead(name string) bool { return comments[strings.ToLower(path.Ext(name))] != "" }

// codeReader tells code from text in a source file, so that token = readToken() is
// shown and TOKEN=abc in a comment is not.
type codeReader struct {
	name string
	// part says that these are some lines of a file and not all of them.
	part bool
	// of is the text that spans were read from.
	of    string
	spans [][2]int
}

// comments is how each language starts a comment. In every one of them a word
// without quotes is a name and never a text. A language that is not here has texts
// without quotes, such as YAML and a shell, or more than one kind of comment, such as
// PHP, Vue and every template.
var comments = map[string]string{
	".go": "//", ".js": "//", ".jsx": "//", ".ts": "//", ".tsx": "//", ".mjs": "//", ".cjs": "//", ".mts": "//", ".cts": "//",
	".java": "//", ".kt": "//", ".scala": "//", ".rs": "//", ".cs": "//", ".swift": "//", ".dart": "//",
	".c": "//", ".cc": "//", ".cpp": "//", ".h": "//",
	".py": "#", ".rb": "#", ".ex": "#", ".exs": "#",
}

// single3 opens and closes a long text in Python.
const single3 = "''" + "'"

// word is one part of a name in code: readAccessToken, OPENAI, utf8.
var word = regexp.MustCompile(`^(?:[A-Z]*[a-z]+)*[A-Z]*[0-9]{0,4}$`)

// isExpression says that a value without quotes is code: it stands outside of every
// text and comment, and it reads as names. Both, because a quote in the wrong place
// can turn texts and code around.
func (c *codeReader) isExpression(s string, from, to int) bool {
	_, ok := comments[strings.ToLower(path.Ext(c.name))]
	if !ok || (from > 0 && strings.ContainsRune("\"'`", rune(s[from-1]))) {
		return false
	}
	value := s[from:to]
	if value == "" || (value[0] >= '0' && value[0] <= '9') {
		return false
	}
	for _, part := range strings.FieldsFunc(value, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9')
	}) {
		if !word.MatchString(part) {
			return false
		}
	}
	return !c.inText(s, from)
}

// inText says that a place in a source file is in a comment or in a quoted text.
func (c *codeReader) inText(s string, at int) bool {
	if c.of != s {
		c.of, c.spans = s, texts(s, comments[strings.ToLower(path.Ext(c.name))], isRaw(c.name))
	}
	i, _ := slices.BinarySearchFunc(c.spans, at, func(span [2]int, at int) int { return span[1] - at })
	return i < len(c.spans) && c.spans[i][0] <= at
}

// closes says that a backtick in Go ends a text. In other languages, and in some lines of
// a file, nobody can say so for certain.
func (c *codeReader) closes(s string, at int) bool {
	if s[at] != '`' || c.part || !isRaw(c.name) || !c.inText(s, at) {
		return false
	}
	i, _ := slices.BinarySearchFunc(c.spans, at, func(span [2]int, at int) int { return span[1] - at - 1 })
	return c.spans[i][0] < at && c.spans[i][1] == at+1 && s[c.spans[i][0]] == '`'
}

// texts are the comments and the quoted texts of a source file, from the first
// character to behind the last.
func texts(s, comment string, raw bool) (out [][2]int) {
	for i := 0; i < len(s); {
		end := -1
		switch {
		case strings.HasPrefix(s[i:], comment) || (comment == "#" && s[i] == '#'):
			if end = strings.IndexByte(s[i:], '\n'); end < 0 {
				end = len(s) - i
			}
		case comment == "//" && strings.HasPrefix(s[i:], "/*"):
			end = closing(s[i:], 2, "*/")
		case isLong(s, i):
			end, _ = longEnd(s[i:], 0)
		case s[i] == '`':
			end = len(s) - i
			if n := tick(s, i+1, raw); n >= 0 {
				end = n + 1 - i
			}
		case s[i] == '"' || s[i] == '\'':
			// An apostrophe in a sentence opens nothing: the line's end closes it.
			j := i + 1
			for j < len(s) && s[j] != s[i] && s[j] != '\n' {
				if s[j] == '\\' {
					j++
				}
				j++
			}
			end = min(j+1, len(s)) - i
		}
		if end < 0 {
			i++
			continue
		}
		out = append(out, [2]int{i, i + end})
		i += end
	}
	return out
}

func closing(s string, from int, with string) int {
	if i := strings.Index(s[from:], with); i >= 0 {
		return from + i + len(with)
	}
	return len(s)
}
