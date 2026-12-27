package modelcall

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
)

const (
	maxDepth = 20
	maxNames = 500
)

// node is one JSON value with the order of its names kept.
type node struct {
	// kind is '{', '[', '"', '0' for a number, 'b' for true or false, 'n' for null.
	kind  byte
	text  string
	names []string
	kids  []*node
}

var (
	errDeep = errors.New("nested too deep")
	errMany = errors.New("too many names")
)

// readJSON reads one value. With an error it returns what it had read by then, so
// that a text that was cut still tells its first names.
func readJSON(text string) (*node, error) {
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	left := maxNames
	n, err := readValue(d, 0, &left)
	if err != nil {
		return n, err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("more than one value")
	}
	return n, nil
}

func readValue(d *json.Decoder, depth int, left *int) (*node, error) {
	t, err := d.Token()
	if err != nil {
		return nil, err
	}
	switch v := t.(type) {
	case json.Delim:
		n := &node{kind: byte(v)}
		if depth >= maxDepth {
			return n, errDeep
		}
		for d.More() {
			if *left--; *left < 0 {
				return n, errMany
			}
			name := ""
			if v == '{' {
				k, err := d.Token()
				if err != nil {
					return n, err
				}
				name, _ = k.(string)
			}
			kid, err := readValue(d, depth+1, left)
			if kid != nil {
				if v == '{' {
					n.names = append(n.names, name)
				}
				n.kids = append(n.kids, kid)
			}
			if err != nil {
				return n, err
			}
		}
		_, err := d.Token()
		return n, err
	case string:
		return &node{kind: '"', text: v}, nil
	case json.Number:
		return &node{kind: '0', text: v.String()}, nil
	case bool:
		if v {
			return &node{kind: 'b', text: "true"}, nil
		}
		return &node{kind: 'b', text: "false"}, nil
	}
	return &node{kind: 'n', text: "null"}, nil
}

// write puts a value down as JSON. It is only ever given a tree, so a value can
// hold quotes and braces and still be one value.
func (n *node) write(b *strings.Builder) {
	switch n.kind {
	case '{':
		b.WriteByte('{')
		for i, k := range n.kids {
			if i > 0 {
				b.WriteByte(',')
			}
			quote(b, n.names[i])
			b.WriteByte(':')
			k.write(b)
		}
		b.WriteByte('}')
	case '[':
		b.WriteByte('[')
		for i, k := range n.kids {
			if i > 0 {
				b.WriteByte(',')
			}
			k.write(b)
		}
		b.WriteByte(']')
	case '"':
		quote(b, n.text)
	default:
		b.WriteString(n.text)
	}
}

func quote(b *strings.Builder, s string) {
	var one strings.Builder
	e := json.NewEncoder(&one)
	e.SetEscapeHTML(false)
	_ = e.Encode(s)
	b.WriteString(strings.TrimSuffix(one.String(), "\n"))
}
