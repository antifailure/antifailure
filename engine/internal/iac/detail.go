package iac

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Reading files in order to compare two versions of them.
//
// A description of production can leave out what it does not know. A comparison
// cannot: a module nobody looked into and a module that is gone look the same. So
// this read follows modules in the same tree, keeps every setting under one path
// whichever language it was written in, and knows what a `moved` block says.

// WithDetail reads for a comparison. With a stack it reads that one Terraform
// folder the way an apply in it would, with the variable files Terraform loads by
// itself and the ones named here. Without one it reads the Kubernetes files.
func WithDetail(stack string, varFiles ...string) Option {
	return func(c *config) {
		c.varFiles, c.detail = varFiles, &detail{stack: stack, calls: new(int), work: new(int)}
	}
}

// Move is a resource that Terraform keeps under another address. To is empty when
// Terraform only forgets it and deletes nothing.
// The keys are those of a single instance, when the block names one.
type Move struct{ From, FromKey, To, ToKey string }

// Written is how a value that could not be read is written, or a hash of one that
// is withheld. It is for telling two versions apart in memory. It never leaves with
// the Reading, and nothing may print it.
func (a Attr) Written() string { return a.written }

// FromVariable reports whether the value of a variable had a part in this setting.
// Without one it is written out in the files, and no values file changes it.
func (a Attr) FromVariable() bool { return a.asked }

// SameWritten reports whether two texts say the same. What they say about an entry
// of a for_each counts only when both have that entry, because a new one changes
// nothing about the others.
func SameWritten(a, b string) bool {
	keys := func(s string) map[string]bool {
		out := map[string]bool{}
		for _, m := range entry.FindAllStringSubmatch(s, -1) {
			out[m[1]] = true
		}
		return out
	}
	inA, inB := keys(a), keys(b)
	shared := func(s string) string {
		return entry.ReplaceAllStringFunc(s, func(m string) string {
			if k := entry.FindStringSubmatch(m)[1]; inA[k] && inB[k] {
				return m
			}
			return ""
		})
	}
	return shared(a) == shared(b)
}

var entry = regexp.MustCompile("\x00([^\x01]*)\x01[^\x01]*\x01")

// eachValue is a value that differs between the entries of a for_each. It cannot be
// one value, so it is the text of every entry, by its key.
func (e *evalCtx) eachValue(parts []string, at Position) cval {
	var b strings.Builder
	b.WriteString(strings.Join(parts, "."))
	for _, k := range slices.Sorted(slices.Values(e.each.keys)) {
		text := e.index(e.each.obj[k], parts[2:], at, "each.value").text(e.detail)
		fmt.Fprintf(&b, "\x00%s\x01%.8x\x01", k, sha256.Sum256([]byte(text)))
	}
	return cval{st: Unreadable, at: at, written: b.String(),
		why: "the value depends on which instance of a for_each this is, which only a plan decides"}
}

type detail struct {
	stack string
	dirs  map[string][]*candidate
	// prefix, inputs and depth describe the module call being read.
	prefix string
	inputs map[string]cval
	depth  int
	calls  *int
	// work is about how much was evaluated.
	work *int
}

const (
	maxModuleDepth = 10
	maxModuleCalls = 500
	maxWork        = 2_000_000
)

// sameValue are the functions that only change the type or the spelling of what
// they are given, so reading through them guesses nothing.
var sameValue = map[string]bool{
	"jsonencode": true, "yamlencode": true, "tostring": true, "tonumber": true,
	"tobool": true, "toset": true, "tolist": true, "tomap": true,
}

// loads reports whether Terraform reads this variable file without being told to.
func (d *detail) loads(rel string) bool {
	return d != nil && d.depth == 0 && path.Dir(rel) == path.Clean(d.stack) &&
		(path.Base(rel) == "terraform.tfvars" || strings.HasSuffix(rel, ".auto.tfvars"))
}

func (d *detail) passInputs(ctx *evalCtx) {
	ctx.given = map[string]bool{}
	for name, v := range d.inputs {
		ctx.given[name] = !v.asked
		if ctx.varDecl[name] && !ctx.sensitive[name] {
			ctx.vars[name] = v
		}
	}
}

func readDetail(cfg *config, byDir map[string][]*candidate, dirs []string, out *Reading) {
	d := cfg.detail
	d.dirs = map[string][]*candidate{}
	for dir, files := range byDir {
		d.dirs[path.Clean(strings.ReplaceAll(dir, "\\", "/"))] = files
	}
	if d.stack == "" {
		for _, dir := range dirs {
			for _, c := range byDir[dir] {
				if c.dialect == DialectKubernetes || c.dialect == DialectKustomize {
					detailYAML(c, out)
				}
			}
		}
		return
	}
	stack := path.Clean(d.stack)
	var files, named []*candidate
	for dir, all := range d.dirs {
		for _, c := range all {
			switch {
			case slices.Contains(cfg.varFiles, c.rel):
				named = append(named, c)
			case dir == stack && (c.dialect == DialectTerraform || c.dialect == DialectTerraformJSON):
				files = append(files, c)
			}
		}
	}
	readTerraform(cfg, append(inOrder(files), named...), out)
	out.Work = *d.work
	if *d.work > maxWork {
		for i := range out.Sources {
			out.Sources[i].Read, out.Sources[i].Why = false, "there is too much to work out in this folder"
		}
	}
}

// inOrder is Terraform's own order, in which the later file wins: terraform.tfvars
// before the automatic ones, and override files after all others.
func inOrder(files []*candidate) []*candidate {
	slices.SortStableFunc(files, func(a, b *candidate) int {
		late := func(c *candidate) int {
			if overrides(c.rel) {
				return 1
			}
			return strings.Count(path.Base(c.rel), ".auto.")
		}
		return late(a) - late(b)
	})
	return files
}

// overrides reports whether a file changes blocks of the other files instead of
// adding its own.
func overrides(rel string) bool {
	base := path.Base(rel)
	return base == "override.tf" || strings.HasSuffix(base, "_override.tf")
}

// override puts the settings of an override block in place of the same ones.
func override(into *Component, by Component) {
	root := func(name string) string {
		if strings.HasPrefix(name, "lifecycle.") {
			return name
		}
		return name[:len(name)-len(strings.TrimLeft(name, "abcdefghijklmnopqrstuvwxyz0123456789_"))]
	}
	replaced := map[string]bool{}
	for _, a := range by.Attrs {
		replaced[root(a.Name)] = true
	}
	into.Attrs = append(slices.DeleteFunc(into.Attrs, func(a Attr) bool { return replaced[root(a.Name)] }), by.Attrs...)
	if replaced["count"] || replaced["for_each"] {
		into.Present = by.Present
	}
}

// detailBlock reads one block at the top of a file.
func detailBlock(cfg *config, ctx *evalCtx, file string, blk hclBlock, out *Reading) {
	d, at := cfg.detail, Position{File: file, Line: blk.pos.Line, Col: blk.pos.Col}
	ctx.each = cval{}
	if a, ok := blk.body.attr("for_each"); ok {
		ctx.each = ctx.eval(a.expr)
	}
	add := func(typ, address string) {
		c := Component{Address: d.prefix + address, Type: typ, At: at, From: DialectTerraform,
			Kind: KindUnknown, Name: blk.labels[len(blk.labels)-1], Present: presenceOf(ctx, blk.body, at)}
		flatten(d, typ, "", bodyValue(ctx, blk.body), at, &c.Attrs)
		if typ == "aws_ssm_parameter" && !slices.ContainsFunc(c.Attrs, func(a Attr) bool { return a.Name == "type" && a.Value.Or("") == "SecureString" }) {
			for i := range c.Attrs {
				c.Attrs[i].Plain = false // it holds settings of every kind
			}
		}
		if overrides(file) {
			if i := slices.IndexFunc(out.Components, func(o Component) bool { return o.Address == c.Address }); i >= 0 {
				override(&out.Components[i], c)
				return
			}
		}
		out.Components = append(out.Components, c)
	}
	switch {
	case blk.typ == "resource" && len(blk.labels) == 2:
		add(blk.labels[0], blk.labels[0]+"."+blk.labels[1])
	case blk.typ == "data" && len(blk.labels) == 2:
		add("data."+blk.labels[0], "data."+blk.labels[0]+"."+blk.labels[1])
	case blk.typ == "module" && len(blk.labels) == 1 && overrides(file):
		// The module was read with the values it had before this block.
		out.Sources = append(out.Sources, Source{Path: file, Dialect: DialectTerraform, Why: "it changes the values of a module"})
	case blk.typ == "module" && len(blk.labels) == 1:
		source := ""
		if a, ok := blk.body.attr("source"); ok {
			source, _ = ctx.eval(a.expr).str().Get()
		}
		files := d.dirs[path.Join(path.Dir(file), source)]
		if !strings.HasPrefix(source, ".") || len(files) == 0 || d.depth >= maxModuleDepth || *d.calls >= maxModuleCalls {
			add("module", "module."+blk.labels[0])
			return
		}
		*d.calls++
		add(LocalModule, "module."+blk.labels[0])
		if here, ok := presenceOf(ctx, blk.body, at).Get(); ok && !here {
			return
		}
		sub, child := *cfg, *d
		child.prefix, child.depth, child.inputs = d.prefix+"module."+blk.labels[0]+".", d.depth+1, map[string]cval{}
		for _, a := range blk.body.attrs {
			ctx.asked = false
			v := ctx.eval(a.expr)
			v.asked = ctx.asked
			child.inputs[a.name] = v
		}
		sub.detail, sub.varFiles = &child, nil
		var tf []*candidate
		for _, c := range files {
			if strings.HasSuffix(c.rel, ".tf") {
				tf = append(tf, c)
			}
		}
		readTerraform(&sub, inOrder(tf), out)
	case blk.typ == "moved", blk.typ == "removed":
		m := Move{}
		m.From, m.FromKey = d.address(blk.body, "from")
		m.To, m.ToKey = d.address(blk.body, "to")
		if life, ok := blk.body.firstBlock("lifecycle"); blk.typ == "removed" && ok {
			if a, has := life.body.attr("destroy"); !has || ctx.eval(a.expr).s != "false" {
				return
			}
		} else if m.To == "" {
			return
		}
		if m.From != "" {
			out.Moves = append(out.Moves, m)
		}
	}
}

// LocalModule is the type of a call of a module in the same tree. What is in the
// module has components of its own, and this one has only the settings of the call.
const LocalModule = "module.local"

// address is a resource address without the key of an instance, and that key.
func (d *detail) address(body hclBody, name string) (address, key string) {
	a, ok := body.attr(name)
	if !ok {
		return "", ""
	}
	text := tokenText(a.expr)
	if i := strings.LastIndex(text, "["); i >= 0 && strings.HasSuffix(text, "]") {
		key = strings.Trim(text[i+1:len(text)-1], `"`)
	}
	return d.prefix + instanceKey.ReplaceAllString(text, ""), key
}

var instanceKey = regexp.MustCompile(`\[[^\]]*\]`)

func tokenText(toks []token) string {
	var b strings.Builder
	for _, t := range toks {
		switch t.kind {
		case tokNewline:
		case tokString, tokHeredoc:
			b.WriteString(`"` + template(t, func(part []token) string { return "${" + tokenText(part) + "}" }) + `"`)
		default:
			b.WriteString(t.text)
		}
	}
	return b.String()
}

// template is a string with something in the place of each interpolation.
func template(t token, fill func([]token) string) string {
	var b strings.Builder
	for _, part := range t.parts {
		b.WriteString(part.lit)
		if part.interp != nil {
			b.WriteString(fill(part.interp))
		}
	}
	return b.String()
}

// writtenAs is an unreadable expression as text, with the values of the variables
// and locals in it, so that a change of one of those is seen as well. inner is the
// text of what it only refers to.
func (e *evalCtx) writtenAs(toks []token, inner string) string {
	fill := func(part []token) string { return e.eval(part).text(e.detail) }
	if len(toks) == 1 && (toks[0].kind == tokString || toks[0].kind == tokHeredoc) {
		return template(toks[0], fill)
	}
	if inner != "" {
		return inner
	}
	out := tokenText(toks)
	for i := 0; i+2 < len(toks) && len(toks) > 3; i++ {
		_, loop := e.loops[toks[i].text]
		if (loop || toks[i].text == "var" || toks[i].text == "local" || toks[i].text == "each") && isPunct(toks[i+1], ".") {
			out += "|" + fill(toks[i:i+3])
		}
	}
	return out
}

// short keeps what is only compared from growing with every use.
func short(s string) string {
	if len(s) <= 4096 {
		return s
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(s)))
}

// spend counts one value that is written out, and reports whether there is work left.
// A value that is used in many places is counted in each of them.
func (d *detail) spend() bool {
	if d == nil {
		return true // YAML, where nothing is used twice
	}
	*d.work += 8
	return *d.work <= maxWork
}

// text is a value without the places it was written at.
func (c cval) text(d *detail) string {
	if !d.spend() {
		return ""
	}
	switch {
	case c.st == Unreadable:
		return c.written
	case c.kind == cvalList:
		var b strings.Builder
		for _, el := range c.list {
			b.WriteString(el.text(d) + ",")
		}
		return short("[" + b.String() + "]")
	case c.kind == cvalObject:
		var b strings.Builder
		for _, k := range slices.Sorted(slices.Values(c.keys)) {
			b.WriteString(k + "=" + c.obj[k].text(d) + ",")
		}
		return short("{" + b.String() + "}")
	}
	return short(c.s)
}

// instanceKeys are the keys a for_each gives, one on a line.
func instanceKeys(d *detail, v cval, at Position) cval {
	keys := v.keys
	for _, el := range v.list {
		if el.st != Known || el.kind != cvalScalar {
			return cval{st: Unreadable, at: at, why: "one of its keys could not be read", written: v.text(d)}
		}
		keys = append(keys, el.s)
	}
	if v.st != Known || v.kind == cvalScalar {
		return cval{st: Unreadable, at: at, why: v.why, written: v.text(d)}
	}
	return scalar(strings.Join(keys, "\n"), at)
}

// document reads a setting whose value is a whole JSON document in a string. A
// part that could not be read becomes a hole in it, and the rest is still read.
func document(ctx *evalCtx, name string, toks []token, v cval) cval {
	if name != "policy" && name != "container_definitions" {
		return v
	}
	toks = trimNewlines(toks)
	if v.st == Unreadable && len(toks) == 1 && (toks[0].kind == tokString || toks[0].kind == tokHeredoc) {
		v = scalar(template(toks[0], func(part []token) string {
			in := ctx.eval(part)
			if in.st != Unreadable {
				return in.text(ctx.detail)
			}
			return hole + fmt.Sprintf("%x", sha256.Sum256([]byte(in.written)))
		}), v.at)
	}
	if v.st != Known || v.kind != cvalScalar {
		return v
	}
	docs, failed := yamlDocuments("", []byte(v.s))
	if len(docs) != 1 || len(failed) > 0 || docs[0].Kind != yaml.MappingNode && docs[0].Kind != yaml.SequenceNode {
		return cval{st: Unreadable, at: v.at, why: "it is not a document this reader can read", written: v.s}
	}
	out := nodeValue(docs[0])
	settle(&out)
	return out
}

const hole = "af_could_not_read_"

// settle forgets positions that count from the start of a string, and makes what
// has a hole in it unreadable again.
func settle(v *cval) {
	v.at = Position{}
	if v.st == Known && v.kind == cvalScalar && strings.Contains(v.s, hole) {
		*v = cval{st: Unreadable, why: "a part of it is decided when Terraform runs", written: v.s}
	}
	for i := range v.list {
		settle(&v.list[i])
	}
	for k, el := range v.obj {
		settle(&el)
		v.obj[k] = el
	}
}

// bodyValue is a block as one value, with nested blocks as lists of objects.
func bodyValue(ctx *evalCtx, body hclBody) cval {
	v := cval{st: Known, kind: cvalObject, obj: map[string]cval{}}
	set := func(name string, val cval) {
		if _, seen := v.obj[name]; !seen {
			v.keys = append(v.keys, name)
		}
		v.obj[name] = val
	}
	for _, a := range body.attrs {
		switch a.name {
		case "ignore_changes":
			set(a.name, scalar(tokenText(a.expr), a.pos))
		case "for_each":
			ctx.asked = false
			val := instanceKeys(ctx.detail, ctx.eval(a.expr), a.pos)
			val.asked = ctx.asked
			set(a.name, val)
		case "depends_on", "provider":
		default:
			ctx.asked = false
			val := document(ctx, a.name, a.expr, ctx.eval(a.expr))
			val.at, val.asked = a.pos, ctx.asked
			set(a.name, val)
		}
	}
	for _, blk := range body.blocks {
		add := func(blk hclBlock) {
			one := bodyValue(ctx, blk.body)
			one.at = blk.pos
			list := v.obj[blk.typ]
			set(blk.typ, cval{st: Known, kind: cvalList, at: blk.pos, list: append(list.list, one)})
		}
		gen, dynamic := blk.generated()
		if !dynamic {
			add(blk)
			continue
		}
		outer := ctx.loops
		for _, entry := range ctx.entries(blk) {
			ctx.loops = maps.Clone(outer)
			if ctx.loops == nil {
				ctx.loops = map[string]cval{}
			}
			ctx.loops[gen.iterator] = entry
			add(gen)
		}
		ctx.loops = outer
	}
	return v
}

// entries are what the name of a dynamic block stands for, once for each block it
// makes. When the for_each could not be read it is one, which holds the text of it.
func (e *evalCtx) entries(blk hclBlock) (out []cval) {
	var all cval
	e.asked = false
	if a, ok := blk.body.attr("for_each"); ok {
		all = e.eval(a.expr)
	}
	entry := func(key, value cval) {
		out = append(out, cval{st: Known, kind: cvalObject, asked: e.asked, keys: []string{"key", "value"}, obj: map[string]cval{"key": key, "value": value}})
	}
	// The text also counts every entry as work, so blocks in blocks cannot multiply.
	hidden := cval{st: Unreadable, at: blk.pos, why: "what the dynamic block goes through could not be read", written: all.text(e.detail)}
	switch {
	case all.st == Known && all.kind == cvalObject:
		for _, k := range slices.Sorted(slices.Values(all.keys)) {
			entry(scalar(k, blk.pos), all.obj[k])
		}
	case all.st == Known && all.kind == cvalList:
		for _, el := range all.list {
			entry(hidden, el) // a place in a list, or in a set the entry itself
		}
	default:
		entry(hidden, hidden)
	}
	return out
}

// envValue is a path that holds the value of an environment variable, under any
// of the ways these files write one. The last group that matched is its name.
var envValue = regexp.MustCompile(`(?:^|\.)(?:(?:env|environment|secrets)\[([^\]]+)\]\.[\w.]+|` +
	`(?:variables|app_settings|environment_variables)\.([^.\[]+))$`)

// EnvName is the environment variable an attribute path sets, if it sets one.
func EnvName(name string) (string, bool) {
	m := envValue.FindStringSubmatch(name)
	if m == nil {
		return "", false
	}
	return m[1] + m[2], true
}

// flatten writes a value out as one attribute for each setting in it. An entry of
// a list goes by its own name when it has one, so that a list in another order is
// the same list.
func flatten(d *detail, resType, name string, v cval, at Position, out *[]Attr) {
	if !d.spend() {
		return
	}
	if v.at.Line > 0 {
		at = Position{File: at.File, Line: v.at.Line, Col: v.at.Col}
	}
	switch {
	case v.st == Known && v.kind == cvalObject:
		for _, key := range v.keys {
			under := strings.ReplaceAll(key, ".", "_")
			if name != "" {
				under = name + "." + under
			}
			el := v.obj[key]
			el.asked = el.asked || v.asked
			flatten(d, resType, under, el, at, out)
		}
	case v.st == Known && v.kind == cvalList:
		for i, el := range v.list {
			el.asked = el.asked || v.asked
			label := strconv.Itoa(i)
			if el.kind == cvalObject {
				if n := el.obj["name"]; n.st == Known && n.kind == cvalScalar {
					label = strings.NewReplacer(".", "_", "[", "_", "]", "_").Replace(n.s)
				} else if i == 0 {
					flatten(d, resType, name, el, at, out)
					continue
				}
			}
			flatten(d, resType, name+"["+label+"]", el, at, out)
		}
	case v.st != Absent:
		*out = append(*out, leaf(resType, name, v, at))
	}
}

// leaf seals one setting. The value of an environment variable is never carried,
// except the port, which is a number the platform tells the application.
func leaf(resType, name string, v cval, at Position) Attr {
	raw := valueAt(v, at)
	key := name
	variable, isEnv := EnvName(name)
	if isEnv {
		key = variable
	}
	a := Attr{Name: name, At: at, written: v.written, asked: v.asked, Value: scrub(resType, instanceKey.ReplaceAllString(key, ""), raw)}
	if s, ok := raw.Get(); ok && a.Value.State() == Withheld {
		// The entry also holds the name of the variable, and maybe of a secret.
		inEntry := isEnv && strings.Contains(name[strings.LastIndex(name, "[")+1:], "].") && !strings.HasSuffix(name, ".value")
		a.Plain = !inEntry && resType != "SealedSecret" && !namesSecret.MatchString(name) && (credentialName(key) || resType != "kubernetes_secret") && looksReal(s)
		if a.Plain {
			a.written = fmt.Sprintf("%x", sha256.Sum256([]byte(s)))
		}
	}
	if isEnv && variable != "PORT" && a.Value.State() == Known {
		a.Value = Refused[string]("the value of an environment variable is not carried", at)
	}
	return a
}

// namesSecret is a setting that says which secret is meant, and not what it is.
var namesSecret = regexp.MustCompile(`(^|\.)secret\w*(\[[^\]]*\])?\.secret$`)

var (
	notASecret = regexp.MustCompile(`(?i)^(true|false|[\d.]+|arn:.*|projects/.*|/.*|https?://[^@]*|@microsoft\..*)$`)
	standsIn   = regexp.MustCompile(`(?i)change.?me|replace|placeholder|example|dummy|todo|your[-_ ]|xxx|\*\*\*|<|^ENC\[|\$[({]|\{\{|localhost|redacted|not.?set`)
)

// looksReal leaves out what only stands for a secret or says where one is.
func looksReal(s string) bool {
	s = strings.TrimSpace(s)
	return len(s) >= 8 && !notASecret.MatchString(s) && !standsIn.MatchString(s)
}

// nodeValue is a YAML node as a value.
func nodeValue(n *yaml.Node) cval {
	v := cval{st: Known, at: Position{Line: n.Line, Col: n.Column}}
	switch n.Kind {
	case yaml.MappingNode:
		v.kind, v.obj = cvalObject, map[string]cval{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			if _, seen := v.obj[n.Content[i].Value]; !seen {
				v.keys = append(v.keys, n.Content[i].Value)
			}
			v.obj[n.Content[i].Value] = nodeValue(n.Content[i+1])
		}
	case yaml.SequenceNode:
		v.kind = cvalList
		for _, el := range n.Content {
			v.list = append(v.list, nodeValue(el))
		}
	case yaml.ScalarNode:
		v.s = n.Value
		if n.Tag == "!!null" {
			v.st = Absent
		}
	default:
		// An alias can lead back to itself, so it is not followed.
		v.st, v.why = Unreadable, "it is a YAML alias"
	}
	return v
}

// detailYAML reads every object in a file, whatever its kind. A kustomization has
// no name of its own, so it goes by its file.
func detailYAML(c *candidate, out *Reading) {
	docs, failed := yamlDocuments(c.rel, c.body)
	for _, doc := range docs {
		m := nodeMap(doc)
		kind, _ := nodeStr(m["kind"])
		meta := nodeMap(m["metadata"])
		name, _ := nodeStr(meta["name"])
		space, _ := nodeStr(meta["namespace"])
		if c.dialect == DialectKustomize {
			kind, name = "Kustomization", c.rel
		}
		if kind == "" || name == "" {
			continue
		}
		at := posOf(c.rel, doc)
		comp := Component{Name: name, Address: strings.TrimPrefix(space+"/"+kind+"/"+name, "/"), Type: kind,
			At: at, From: c.dialect, Kind: KindUnknown, Present: Resolved(true, at)}
		typ := kind
		if kind == "Secret" {
			typ = "kubernetes_secret"
			for _, k := range []string{"stringData", "data"} {
				if n, ok := m[k]; ok {
					flatten(nil, typ, "data", nodeValue(n), at, &comp.Attrs)
				}
			}
		} else {
			flatten(nil, typ, "", nodeValue(doc), at, &comp.Attrs)
		}
		out.Components = append(out.Components, comp)
	}
	if len(failed) > 0 && !strings.Contains(string(c.body), "apiVersion:") {
		return // any other YAML
	}
	src := Source{Path: c.rel, Dialect: c.dialect, Read: len(failed) == 0, Why: strings.Join(failed, "; ")}
	out.Sources = append(out.Sources, src)
}
