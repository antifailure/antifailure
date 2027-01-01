package detect

import (
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Keep the Compose key through coalescing. The package can give the
// service a different name. Raw settings never travel in findings.
type composeOrigin struct{ name, file string }

func publicAddress(name string) bool {
	switch name {
	case "ROOT_URL", "APP_URL", "BASE_URL", "SITE_URL", "PUBLIC_URL", "NEXTAUTH_URL", "AUTH_URL", "APP_BASE_URL", "PUBLIC_BASE_URL", "NEXT_PUBLIC_APP_URL", "NEXT_PUBLIC_SITE_URL", "NEXT_PUBLIC_BASE_URL", "VITE_APP_URL", "VITE_SITE_URL":
		return true
	}
	return false
}

func exampleAddress(value string) bool {
	v := strings.ToLower(strings.TrimSpace(value))
	switch v {
	case "changeme", "change-me", "change_me", "replace-me", "replace_me", "placeholder", "<url>", "<your-url>", "<your_url>", "your_url_here":
		return true
	}
	if !strings.Contains(v, "://") {
		v = "http://" + v
	}
	u, err := url.Parse(v)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	host := strings.TrimSuffix(u.Hostname(), ".")
	switch host {
	case "localhost", "127.0.0.1", "0.0.0.0", "example.com", "example.org", "example.net", "<domain>", "<your-domain>":
		return true
	}
	return strings.HasSuffix(host, ".example.com") || strings.HasSuffix(host, ".invalid")
}

// Only unambiguous local options belong in a committed file. A database
// login, a secret default or a URL pointing outside this stack stays out.
var privateSetting = regexp.MustCompile(`(?i)(?:password|passwd|secret|token|credential|private|signature|cookie|authorization|(?:^|_)(?:auth|pwd|pass|key|dsn|jwt|salt|cert)(?:_|$))`)
var simpleSetting = regexp.MustCompile(`^[a-zA-Z0-9_./,: +%-]{1,256}$`)

func plainSetting(name, value string, local map[string]bool) bool {
	if !validEnvName(name) || privateSetting.MatchString(name) || secretArgument.MatchString(name+"="+value) ||
		isDatabaseURLName(name) || isProductionURLName(name) || redisKey.MatchString(name) ||
		strings.HasPrefix(name, "AF_") || !showable(value) || strings.ContainsAny(value, "@$\r\n") {
		return false
	}
	switch strings.ToUpper(name) {
	case "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "PATH", "NODE_OPTIONS", "LD_PRELOAD", "HOST", "PGHOST", "PGUSER", "PGDATABASE", "PGPORT":
		return false
	}
	if !strings.Contains(value, "://") {
		return value == "" || simpleSetting.MatchString(value) && !strings.Contains(value, "..")
	}
	u, err := url.Parse(value)
	if err != nil || !local[u.Hostname()] || u.User != nil || u.Fragment != "" || len(value) > 2048 {
		return false
	}
	switch u.Scheme {
	case "mongodb", "http", "https", "tcp", "grpc", "ws", "wss":
	default:
		return false
	}
	// Never carry arbitrary query parameters into a manifest.
	return u.RawQuery == "" || u.RawQuery == "directConnection=true" || u.RawQuery == "directConnection=false"
}

func (c *candidate) matchesRelease(r *Repo, s schema.Service, in composeService) bool {
	if len(c.recipes) > 0 || in.hasBuild || fromImage(s) || in.image == "" {
		return true
	}
	if s.Build == nil || s.Build.Dockerfile == "" {
		return false
	}
	body, ok := r.ReadString(s.Build.Dockerfile)
	if !ok {
		return false
	}
	df := dockerStage(body, s.Build.Target)
	port := in.port
	if raw := in.envValues["PORT"]; raw != "" {
		n, err := strconv.Atoi(composeDefault(raw))
		if err != nil || port != 0 && port != n {
			return false
		}
		port = n
	}
	if port == 0 || port != s.Port || !slices.Contains(df.ports, port) && portFromCommand(df.entry+" "+df.cmd) != port {
		return false
	}
	_, image := ownerAndName(imageRepository(in.image))
	return !c.publishedAsk || sanitizeServiceName(in.name) == sanitizeServiceName(r.RootName()) || image == strings.ToLower(r.RootName()) || image == s.Name
}

func draftSettings(r *Repo, m *schema.Manifest, byName map[string]*candidate, p *Proposals, questions *[]Question) {
	stacks := map[string][]composeService{}
	local := map[string]bool{}
	for _, s := range m.Services {
		local[s.Name] = true
	}
	for i := range m.Services {
		s := &m.Services[i]
		c := byName[s.Name]
		if c == nil {
			continue
		}
		values := map[string]string{}
		uncertain := false
		for _, origin := range c.origins {
			if _, ok := stacks[origin.file]; !ok {
				body, _ := r.ReadString(origin.file)
				stacks[origin.file] = parseCompose(body)
			}
			for _, in := range stacks[origin.file] {
				if sanitizeServiceName(in.name) != origin.name {
					continue
				}
				if !c.matchesRelease(r, *s, in) {
					uncertain = true
				}
				for name, raw := range in.envValues {
					v, why := composeValue(raw)
					if why != "" || !validEnvName(name) {
						continue
					}
					if prev, ok := values[name]; ok && prev != v {
						uncertain = true
					}
					values[name] = v
				}
			}
		}
		if uncertain && (len(values) > 0 || len(s.DependsOn) > 0) {
			s.DependsOn = nil
			delete(p.hosts, s.Name)
			if c.published != "" && !c.publishedAsk {
				*questions = append(*questions, publishedImageQuestion(c))
			}
			p.Unapplied = append(p.Unapplied, fmt.Sprintf("Check the Compose settings for %s. The image or port does not match.", s.Name))
		}
		if s.Kind == schema.ServiceWeb && (i == 0 || normalizeDir(s.Path) != "") {
			for name, value := range exampleSettings(r, s.Path, i == 0) {
				if _, exists := values[name]; !uncertain && (!exists || !exampleAddress(value)) {
					values[name] = value
				}
			}
		}
		for _, name := range sortedEnvNames(values) {
			value := values[name]
			if len(c.recipes) == 1 {
				value = c.recipes[0].setting(value)
			}
			if slices.ContainsFunc(s.Env, func(e schema.EnvVar) bool { return e.Name == name }) {
				continue
			}
			entry := schema.EnvVar{Name: name}
			switch {
			case uncertain:
				if value == "" || privateSetting.MatchString(name) || isPlatformEnvName(name) || isDatabaseURLName(name) {
					continue
				}
			case publicAddress(name):
				if s.Kind != schema.ServiceWeb || !exampleAddress(value) {
					continue
				}
				entry.PublicURL = true
			case name == "PORT" && s.Kind == schema.ServiceWeb && value != strconv.Itoa(s.Port):
				continue
			case plainSetting(name, value, local):
				entry.SetLiteral(value)
			default:
				continue
			}
			s.Env = append(s.Env, entry)
			if i == 0 && !uncertain {
				for j, d := range p.Env {
					if d.Name == name {
						if entry.PublicURL {
							d.Class, d.Why = EnvClassProvided, "the address where this service opens"
						} else {
							d.Class, d.Why = EnvClassValue, "a setting from Compose"
						}
						p.Env[j] = d
					}
				}
			}
		}
		slices.SortStableFunc(s.Env, func(a, b schema.EnvVar) int { return strings.Compare(a.Name, b.Name) })
	}
}

func exampleSettings(r *Repo, dir string, primary bool) map[string]string {
	out := map[string]string{}
	dirs := []string{dir}
	if primary && dir != "" {
		dirs = append(dirs, "")
	}
	for _, folder := range dirs {
		for _, file := range envExampleNames {
			p := path.Join(folder, file)
			if !r.Exists(p) {
				continue
			}
			body, _ := r.ReadString(p)
			for _, line := range strings.Split(body, "\n") {
				key, value, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(line), "export "), "=")
				key = strings.TrimSpace(key)
				if !ok || !publicAddress(key) {
					continue
				}
				value, _, _ = strings.Cut(value, " #")
				value = strings.Trim(strings.TrimSpace(value), `"'`)
				if value != "" && (out[key] == "" || !exampleAddress(value)) {
					out[key] = value
				}
			}
		}
	}
	return out
}
