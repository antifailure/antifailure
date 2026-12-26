package pip

import (
	"errors"
	"fmt"

	"github.com/pelletier/go-toml/v2"
)

// The bounds of a lockfile somebody can put into a pull request. Without them a
// file of a few MB holds the whole run: a key of a million parts becomes a map in
// a map a million deep, and a table of a million keys is searched once for each
// of them. The largest of sixteen real lockfiles, Airflow's uv.lock, has 3.4 MB,
// and each bound leaves room for three times what it needs.
const (
	// MaxTOML is the size of a TOML file in bytes.
	MaxTOML = 11 << 20
	// MaxParts is how many parts a key has, as a.b.c has three.
	MaxParts = 12
	// MaxNested is how deep lists and tables are written into each other.
	MaxNested = 24
	// MaxSearch is how many comparisons the search for a repeated key takes.
	MaxSearch = 200_000_000
	// MaxFiles is how many files the requirements files of a repository lead to.
	MaxFiles = 100
)

// TOML decodes a file after it was found to be within the bounds.
func TOML(raw []byte) (map[string]any, error) {
	if err := bounded(raw); err != nil {
		return nil, err
	}
	var out map[string]any
	if err := toml.Unmarshal(raw, &out); err != nil {
		// What the decoder says quotes the file, and a report is read by others.
		return nil, errors.New("it is not valid TOML")
	}
	return out, nil
}

// bounded reads the file once, byte by byte, and counts. It does not check that
// the file is valid: the decoder does, once it is safe to let it.
func bounded(raw []byte) error {
	if len(raw) > MaxTOML {
		return fmt.Errorf("it is larger than %d MB", MaxTOML>>20)
	}
	// keys counts the keys of the table being written, and of each inline table
	// that is open. headers counts the tables since the last [[list]] entry.
	keys, headers, parts, search := []int{0}, 0, 1, 0
	inKey, inHeader := true, false
	add := func(n *int) {
		search += *n
		*n++
	}
	for i := 0; i < len(raw); i++ {
		switch c := raw[i]; c {
		case '#':
			for i+1 < len(raw) && raw[i+1] != '\n' {
				i++
			}
		case '"', '\'':
			i = closing(raw, i)
		case '.':
			if inKey {
				if parts++; parts > MaxParts {
					return fmt.Errorf("a key in it has more than %d parts", MaxParts)
				}
			}
		case '=':
			if inKey {
				// Every part of a key is a table that is searched.
				keys[len(keys)-1] += parts - 1
				add(&keys[len(keys)-1])
			}
			inKey, parts = false, 1
		case '\n':
			if len(keys) == 1 {
				inKey, inHeader, parts = true, false, 1
			}
		case ',':
			inKey, parts = keys[len(keys)-1] >= 0 && len(keys) > 1, 1
		case '{', '[':
			if inKey && len(keys) == 1 && c == '[' {
				if inHeader {
					headers = 0 // The second bracket: a new entry of a list.
				} else {
					inHeader = true
					keys[0] = 0
					add(&headers)
				}
				continue
			}
			if len(keys) > MaxNested {
				return fmt.Errorf("it is nested more than %d deep", MaxNested)
			}
			open := -1 // A list has no keys.
			if c == '{' {
				open = 0
			}
			keys, inKey, parts = append(keys, open), c == '{', 1
		case '}', ']':
			if len(keys) > 1 {
				keys = keys[:len(keys)-1]
			}
			inKey = inHeader && len(keys) == 1
		}
		if search > MaxSearch {
			return errors.New("a table in it has too many keys")
		}
	}
	return nil
}

// closing is the last byte of the string that opens at i.
func closing(raw []byte, i int) int {
	quote := raw[i]
	long := i+2 < len(raw) && raw[i+1] == quote && raw[i+2] == quote
	if long {
		i += 2
	}
	for i++; i < len(raw); i++ {
		switch {
		case raw[i] == '\\' && quote == '"':
			i++
		case raw[i] == '\n' && !long:
			return i - 1 // Not valid, and the decoder says so.
		case raw[i] == quote && !long:
			return i
		case raw[i] == quote && i+2 < len(raw) && raw[i+1] == quote && raw[i+2] == quote:
			// The string can end in up to two quotes of its own.
			for i += 2; i+1 < len(raw) && raw[i+1] == quote; i++ {
			}
			return i
		}
	}
	return len(raw) - 1
}
