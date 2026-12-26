package credentials

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"regexp"
	"strings"
)

// maxConfig is the largest file read as a Firebase configuration. Real ones are a
// few kilobytes.
const maxConfig = 64 << 10

// firebaseFile answers whether a Google key is the key field of a Firebase
// configuration, which an app ships to every browser and phone and Google
// documents as public. Any other Google key is a secret, however close it is.
//
// The key has to be the whole value of that field, in a file or an object that
// was read from its start to its end. Anything that does not parse, that
// says the same field twice, or that is too large to be a configuration, is not
// proof.
type firebaseFile struct {
	text string
	// keys are the values of the key field, read from the file once.
	keys map[string]bool
}

func (f *firebaseFile) isPublic(at int, key string) bool {
	if len(key) != 39 || len(f.text) > maxConfig {
		return false
	}
	if envField.MatchString(f.text[max(0, at-256):at]) {
		return true
	}
	if f.keys == nil {
		f.keys = map[string]bool{}
		for _, keys := range [][]string{androidKeys(f.text), appleKeys(f.text), webKeys(f.text)} {
			for _, k := range keys {
				f.keys[k] = true
			}
		}
	}
	return f.keys[key]
}

// envField is an environment variable whose name says both that it is Firebase's
// and that the build publishes it.
var envField = regexp.MustCompile(`\b(?:NEXT_PUBLIC|NUXT_PUBLIC|EXPO_PUBLIC|REACT_APP|GATSBY|VITE|PUBLIC)_FIREBASE_API_KEY["']?\s*[:=]\s*["']?$`)

// androidKeys reads google-services.json.
func androidKeys(text string) []string {
	var file struct {
		Client []struct {
			Info struct {
				App string `json:"mobilesdk_app_id"`
			} `json:"client_info"`
			Keys []struct {
				Current string `json:"current_key"`
			} `json:"api_key"`
		} `json:"client"`
	}
	if json.Unmarshal([]byte(text), &file) != nil {
		return nil
	}
	var out []string
	for _, c := range file.Client {
		for _, k := range c.Keys {
			if c.Info.App != "" {
				out = append(out, k.Current)
			}
		}
	}
	return out
}

// appleKeys reads GoogleService-Info.plist: one dictionary of names and values.
func appleKeys(text string) []string {
	values := map[string]string{}
	d := xml.NewDecoder(strings.NewReader(text))
	var path []string
	var name, value string
	for {
		token, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil
		}
		switch t := token.(type) {
		case xml.StartElement:
			path, value = append(path, t.Name.Local), ""
		case xml.CharData:
			value += string(t)
		case xml.EndElement:
			where := strings.Join(path, "/")
			path = path[:len(path)-1]
			switch where {
			case "plist/dict/key":
				name = value
			case "plist/dict/string":
				if _, twice := values[name]; twice {
					return nil
				}
				values[name] = value
			}
		}
	}
	if values["GOOGLE_APP_ID"] == "" {
		return nil
	}
	return []string{values["API_KEY"]}
}

// The web configuration is an object in JavaScript or JSON. It counts when all
// of it, from brace to brace, is names with plain values.
const (
	comment = `//[^\n]*\n|/\*(?:[^*]|\*+[^*/])*\*+/`
	space   = `(?:\s|` + comment + `)*`
	quoted  = `"[^"\\\n]*"|'[^'\\\n]*'|` + "`[^`\\\\$]*`"
	pair    = `["']?(\w+)["']?` + space + `:` + space + `(` + quoted + `|[\w.$]+)`
)

var (
	webObject  = regexp.MustCompile(`\{` + space + pair + `(?:` + space + `,` + space + pair + `)*` + space + `,?` + space + `\}`)
	webPair    = regexp.MustCompile(pair)
	webComment = regexp.MustCompile(quoted + `|` + comment)
)

func webKeys(text string) []string {
	var out []string
	for _, object := range webObject.FindAllString(text, -1) {
		if key, ok := webConfig(object); ok {
			out = append(out, key)
		}
	}
	return out
}

// webConfig is the key of one object, when the object is a configuration.
func webConfig(object string) (string, bool) {
	object = webComment.ReplaceAllStringFunc(object, func(s string) string {
		if s[0] == '/' {
			return " "
		}
		return s
	})
	values := map[string]string{}
	for _, p := range webPair.FindAllStringSubmatch(object, -1) {
		if _, twice := values[p[1]]; twice {
			return "", false
		}
		values[p[1]] = strings.Trim(p[2], "\"'`")
	}
	return values["apiKey"],
		values["messagingSenderId"] != "" || strings.HasSuffix(values["authDomain"], ".firebaseapp.com")
}
