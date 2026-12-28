package modelcall

import (
	"strings"
)

// graphql reads a document and writes it again from what it understood. The names
// of the fields that are asked for are the shape of the answer, so they matter
// here more than anywhere. Comments, texts, numbers and default values do not
// leave, and a name that is no word of the code becomes a mark.
//
// It knows queries, mutations, subscriptions and fragments, which is what a
// client sends. Anything else is not understood, and then nothing of it is said.
func (w *reducer) graphql(text string) (string, bool) {
	toks, ok := gqlTokens(text)
	if !ok || len(toks) == 0 {
		return "", false
	}
	p := &gql{w: w, toks: toks}
	var defs []string
	for p.at < len(p.toks) {
		d := p.definition()
		if p.bad {
			return "", false
		}
		defs = append(defs, d)
	}
	return strings.Join(defs, " "), true
}

type gqlTok struct {
	// kind is 'n' for a name, 'v' for a text or a number, and 'p' for the rest.
	kind byte
	text string
}

func gqlTokens(s string) ([]gqlTok, bool) {
	var out []gqlTok
	for i := 0; i < len(s); {
		if len(out) > 4*maxNames {
			return nil, false
		}
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == ',' || strings.HasPrefix(s[i:], "\ufeff"):
			if c == 0xEF {
				i += 2
			}
			i++
		case c == '#':
			for i < len(s) && s[i] != '\n' && s[i] != '\r' {
				i++
			}
		case strings.HasPrefix(s[i:], `"""`):
			i += 3
			for !strings.HasPrefix(s[i:], `"""`) {
				if i >= len(s) {
					return nil, false
				}
				if strings.HasPrefix(s[i:], `\"""`) {
					i += 3
				}
				i++
			}
			i += 3
			out = append(out, gqlTok{'v', "?"})
		case c == '"':
			for i++; ; i++ {
				if i >= len(s) || s[i] == '\n' {
					return nil, false
				}
				if s[i] == '\\' {
					i++
					continue
				}
				if s[i] == '"' {
					break
				}
			}
			i++
			out = append(out, gqlTok{'v', "?"})
		case c == '-' || (c >= '0' && c <= '9'):
			for i++; i < len(s) && (strings.IndexByte("0123456789.eE+-", s[i]) >= 0); i++ {
			}
			out = append(out, gqlTok{'v', "?"})
		case c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z'):
			j := i
			for i < len(s) && (s[i] == '_' || (s[i] >= '0' && s[i] <= '9') || (s[i] >= 'a' && s[i] <= 'z') || (s[i] >= 'A' && s[i] <= 'Z')) {
				i++
			}
			out = append(out, gqlTok{'n', s[j:i]})
		case strings.HasPrefix(s[i:], "..."):
			out = append(out, gqlTok{'p', "..."})
			i += 3
		case strings.IndexByte("!$&():=@[]{|}", c) >= 0:
			out = append(out, gqlTok{'p', string(c)})
			i++
		default:
			return nil, false
		}
	}
	return out, true
}

type gql struct {
	w     *reducer
	toks  []gqlTok
	at    int
	depth int
	bad   bool
}

func (p *gql) is(text string) bool {
	return !p.bad && p.at < len(p.toks) && p.toks[p.at].kind != 'v' && p.toks[p.at].text == text
}

func (p *gql) take(text string) bool {
	if p.is(text) {
		p.at++
		return true
	}
	return false
}

func (p *gql) need(text string) {
	if !p.take(text) {
		p.bad = true
	}
}

// word is the next name, raw. It is for the grammar and not for writing.
func (p *gql) word() string {
	if p.bad || p.at >= len(p.toks) || p.toks[p.at].kind != 'n' {
		p.bad = true
		return ""
	}
	p.at++
	return p.toks[p.at-1].text
}

// name is the next name as it may leave.
func (p *gql) name() string {
	n := p.word()
	if p.bad {
		return ""
	}
	return p.w.name(n)
}

// scalars are the types that every schema has.
var scalars = map[string]bool{"ID": true, "String": true, "Int": true, "Float": true, "Boolean": true}

func (p *gql) typeName() string {
	n := p.word()
	if scalars[n] {
		return n
	}
	return p.w.name(n)
}

func (p *gql) definition() string {
	if p.is("{") {
		return p.selection()
	}
	word := p.word()
	switch word {
	case "query", "mutation", "subscription":
		out := word
		if !p.is("{") && !p.is("(") && !p.is("@") {
			out += " " + p.name()
		}
		if p.take("(") {
			var vars []string
			for !p.bad && !p.take(")") {
				p.need("$")
				v := "$" + p.name()
				p.need(":")
				v += ": " + p.typeOf()
				if p.take("=") {
					p.value()
					v += " = ?"
				}
				vars = append(vars, v+p.directives())
			}
			out += "(" + strings.Join(vars, ", ") + ")"
		}
		return out + p.directives() + " " + p.selection()
	case "fragment":
		out := "fragment " + p.name()
		p.need("on")
		return out + " on " + p.typeName() + p.directives() + " " + p.selection()
	}
	p.bad = true
	return ""
}

func (p *gql) deeper() bool {
	if p.depth++; p.depth > maxDepth {
		p.bad = true
	}
	return !p.bad
}

func (p *gql) typeOf() string {
	if !p.deeper() {
		return ""
	}
	defer func() { p.depth-- }()
	var out string
	if p.take("[") {
		out = "[" + p.typeOf() + "]"
		p.need("]")
	} else {
		out = p.typeName()
	}
	if p.take("!") {
		out += "!"
	}
	return out
}

func (p *gql) selection() string {
	if !p.deeper() {
		return ""
	}
	defer func() { p.depth-- }()
	p.need("{")
	var out []string
	for !p.bad && !p.take("}") {
		if p.take("...") {
			switch {
			case p.take("on"):
				out = append(out, "... on "+p.typeName()+p.directives()+" "+p.selection())
			case p.is("{") || p.is("@"):
				out = append(out, "..."+p.directives()+" "+p.selection())
			default:
				out = append(out, "..."+p.name()+p.directives())
			}
			continue
		}
		f := p.name()
		if p.take(":") {
			f += ": " + p.name()
		}
		f += p.arguments() + p.directives()
		if p.is("{") {
			f += " " + p.selection()
		}
		out = append(out, f)
	}
	return "{ " + strings.Join(out, " ") + " }"
}

func (p *gql) arguments() string {
	if !p.take("(") {
		return ""
	}
	var out []string
	for !p.bad && !p.take(")") {
		n := p.name()
		p.need(":")
		out = append(out, n+": "+p.value())
	}
	return "(" + strings.Join(out, ", ") + ")"
}

func (p *gql) directives() string {
	out := ""
	for p.take("@") {
		out += " @" + p.name() + p.arguments()
	}
	return out
}

// value writes a variable by name, an enum's word when the code knows it, and a
// text or a number as a question mark.
func (p *gql) value() string {
	if !p.deeper() {
		return ""
	}
	defer func() { p.depth-- }()
	switch {
	case p.bad || p.at >= len(p.toks):
		p.bad = true
		return ""
	case p.toks[p.at].kind == 'v':
		p.at++
		return "?"
	case p.take("$"):
		return "$" + p.name()
	case p.take("["):
		var out []string
		for !p.bad && !p.take("]") {
			out = append(out, p.value())
		}
		return "[" + strings.Join(out, ", ") + "]"
	case p.take("{"):
		var out []string
		for !p.bad && !p.take("}") {
			n := p.name()
			p.need(":")
			out = append(out, n+": "+p.value())
		}
		return "{" + strings.Join(out, ", ") + "}"
	case p.take("true"), p.take("false"):
		return "?"
	case p.take("null"):
		return "null"
	}
	return p.name()
}
