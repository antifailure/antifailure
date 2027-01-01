package detect

import (
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// Read only literal fields at the top of devServer. Nested client and
// proxy ports describe other connections. Never evaluate a JS config.
var webpackTokens = regexp.MustCompile("//[^\\n]*|(?s:/\\*.*?\\*/)|`(?:\\\\.|[^`\\\\])*`|" + `"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[\w$]+|\S`)
var httpFlag = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
var makeDev = regexp.MustCompile(`^make ([A-Za-z0-9_-]+)$`)
var makeVariable = regexp.MustCompile(`^\$\(([A-Za-z_][A-Za-z0-9_]*)\)$`)
var webpackServe = regexp.MustCompile(`^(?:\./)?(?:node_modules/\.bin/)?webpack serve(?: --(?:progress|mode[= ]development))*$`)

func devServerFields(body string) map[string]string {
	if len(body) > 512<<10 {
		return nil
	}
	var tokens []string
	for _, tok := range webpackTokens.FindAllString(body, -1) {
		if !strings.HasPrefix(tok, "//") && !strings.HasPrefix(tok, "/*") {
			tokens = append(tokens, tok)
		}
	}
	at := -1
	for i, t := range tokens {
		if strings.Trim(t, `"'`) == "devServer" && i+2 < len(tokens) && tokens[i+1] == ":" {
			if at >= 0 {
				return nil
			}
			at = i + 2
		}
	}
	if at < 0 {
		return nil
	}
	// A build can disable the dev server in production and return the
	// development settings from a local, zero-argument function.
	if at+5 < len(tokens) && strings.Join(tokens[at+1:at+5], "") == "?{}:" {
		at += 5
	}
	if tokens[at] != "{" {
		if at+2 >= len(tokens) || tokens[at+1] != "(" || tokens[at+2] != ")" {
			return nil
		}
		fn := tokens[at]
		at = -1
		for i, t := range tokens {
			if t == "function" && i+6 < len(tokens) && tokens[i+1] == fn && strings.Join(tokens[i+2:i+7], "") == "(){return{" {
				if at >= 0 {
					return nil
				}
				at = i + 6
			}
		}
		if at < 0 {
			return nil
		}
	}
	fields := map[string]string{}
	depth := 0
	for i := at; i < len(tokens); i++ {
		switch tokens[i] {
		case "{", "[", "(":
			depth++
		case "}", "]", ")":
			depth--
			if depth == 0 {
				return fields
			}
		case ".":
			if depth == 1 && i+1 < len(tokens) && tokens[i+1] == "." {
				return nil
			}
		case ":":
			if depth != 1 || i+2 >= len(tokens) {
				continue
			}
			if i < 2 || tokens[i-2] != "{" && tokens[i-2] != "," {
				continue
			}
			key := strings.Trim(tokens[i-1], `"'`)
			if _, seen := fields[key]; seen {
				return nil
			}
			fields[key] = "dynamic"
			// Some projects expose an explicit switch for plain HTTP. The
			// server option here is a string, so setting server.type fails.
			if key == "server" && i+10 < len(tokens) && strings.Join(tokens[i+1:i+5], "") == "process.env." &&
				httpFlag.MatchString(tokens[i+5]) && !privateSetting.MatchString(tokens[i+5]) &&
				tokens[i+6] == "?" && strings.Trim(tokens[i+7], `"'`) == "http" && tokens[i+8] == ":" &&
				strings.Trim(tokens[i+9], `"'`) == "https" && (tokens[i+10] == "," || tokens[i+10] == "}") {
				fields["httpFlag"] = tokens[i+5]
			}
			if tokens[i+2] == "," || tokens[i+2] == "}" {
				fields[key] = strings.Trim(tokens[i+1], `"'`)
			}
		}
	}
	return nil
}

// A Make variable used as the dev target's command can be overridden on
// the make command line without replacing any prerequisite build steps.
func makeServer(r *Repo, dir, script string) (string, string) {
	m := makeDev.FindStringSubmatch(script)
	if m == nil {
		return "", ""
	}
	file := path.Join(dir, "Makefile")
	if !r.Exists(file) {
		return "", ""
	}
	body, _ := r.ReadString(file)
	var target bool
	var key string
	lines := strings.Split(body, "\n")
	for _, line := range lines {
		if strings.HasPrefix(line, "\t") {
			if target {
				if v := makeVariable.FindStringSubmatch(strings.TrimSpace(line)); v != nil {
					key = v[1]
				}
			}
			continue
		}
		if name, _, ok := strings.Cut(line, ":"); ok {
			target = strings.TrimSpace(name) == m[1]
		}
	}
	if key == "" {
		return "", ""
	}
	var serve string
	for _, line := range lines {
		name, value, _ := strings.Cut(line, "=")
		value = strings.TrimSpace(value)
		if strings.TrimSpace(name) == key && webpackServe.MatchString(value) {
			if serve != "" && value != serve {
				return "", ""
			}
			serve = value
		}
	}
	return key, serve
}

func webpackListener(r *Repo, dir string, pkg packageJSON) (port int, command string) {
	script := strings.TrimSpace(pkg.Scripts["start"])
	if portFromCommand(script) != 0 {
		return 0, ""
	}
	key, serve := makeServer(r, dir, script)
	version := pkg.allDeps()["webpack-dev-server"]
	direct := strings.Contains(script, "webpack serve") || strings.Contains(script, "webpack-dev-server")
	viaMake := serve != "" || version != "" && makeDev.MatchString(script)
	if !direct && !viaMake {
		return 0, ""
	}
	for _, name := range []string{"webpack.config.js", "webpack.config.cjs", "webpack.config.mjs", "webpack.config.ts"} {
		file := path.Join(dir, name)
		if !r.Exists(file) {
			continue
		}
		body, _ := r.ReadString(file)
		fields := devServerFields(body)
		if fields == nil {
			return 0, ""
		}
		if raw := fields["port"]; raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > 65535 {
				return 0, ""
			}
			port = n
		}
		// A webpack server bound to loopback cannot answer the app copy's
		// HTTP forwarder. Limit the override to the exact Make invocation.
		if serve != "" && fields["host"] == "localhost" && startCommandPrefix(r) == "npm run" && strings.HasPrefix(strings.TrimLeft(version, "~^"), "5.") {
			if fields["server"] != "" && fields["server"] != "http" {
				flag := fields["httpFlag"]
				if fields["server"] != "dynamic" || !httpFlag.MatchString(flag) {
					return port, ""
				}
				serve = flag + "=1 " + serve
			}
			if port == 0 {
				port = 8080
			}
			command = fmt.Sprintf(`npm run start -- "%s=%s --host 0.0.0.0 --port $PORT"`, key, serve)
		}
		return port, command
	}
	return 0, ""
}
