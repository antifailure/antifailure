package detect

import (
	"path"
	"regexp"
	"slices"

	"gopkg.in/yaml.v3"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

var redisImage = regexp.MustCompile(`^(?:docker\.io/(?:library/)?)?redis(?::[a-zA-Z0-9_.-]+)?$`)
var redisKey = regexp.MustCompile(`^(?:[A-Z][A-Z0-9_]*_)?REDIS_URL$`)
var redisEndpoint = regexp.MustCompile(`^redis://([a-z][a-z0-9-]*)(?::6379)?(?:/(0|[1-9]|1[0-5])?)?$`)

// Only the stock server with no custom settings can be run as an empty cache.
func plainRedis(node *yaml.Node, s composeService) bool {
	if node.Kind != yaml.MappingNode || !redisImage.MatchString(s.image) || sanitizeServiceName(s.name) != s.name {
		return false
	}
	for i := 0; i < len(node.Content); i += 2 {
		switch node.Content[i].Value {
		case "image", "restart", "ports", "expose", "healthcheck":
		default:
			return false
		}
	}
	return true
}

// Never carry a Compose URL into a finding. Keep only a declared local
// service name and a database number. A password or query disqualifies it.
func (s *composeService) redisLinks(file string, caches map[string]string) []Finding {
	if !s.hasBuild || len(caches) == 0 {
		return nil
	}
	dockerfile := s.dockerfile
	if dockerfile == "" {
		dockerfile = path.Join(dirOf(file), s.buildContext, "Dockerfile")
	}
	var links []Finding
	for _, key := range s.envNames {
		if !redisKey.MatchString(key) || !validEnvName(key) {
			continue
		}
		match := redisEndpoint.FindStringSubmatch(composeDefault(s.envValues[key]))
		if match == nil || caches[match[1]] == "" {
			links = append(links, Finding{Kind: KindNote, Subject: "redis.local", Value: key, Evidence: file})
			continue
		}
		if s.soft[match[1]] {
			links = append(links, Finding{Kind: KindNote, Subject: sanitizeServiceName(s.name) + ".host", Value: match[1], Evidence: file, Confidence: High})
		}
		links = append(links, Finding{Kind: KindNote, Subject: "redis.local", Value: key, Evidence: file,
			Extra: map[string]string{"cache": match[1], "db": orDefault(match[2], "0"), "dockerfile": dockerfile}})
	}
	return links
}

// Several Compose processes may share the image that runs migrations.
// Wire only that build, and only when the settings agree.
func wireRedis(findings []Finding, m *schema.Manifest, p *Proposals, byName map[string]*candidate) {
	var link *Finding
	for i := range findings {
		f := &findings[i]
		if f.Kind != KindNote || f.Subject != "redis.local" || f.Analyzer != "compose" {
			continue
		}
		if f.Extra["cache"] == "" || link != nil && (link.Value != f.Value || link.Evidence != f.Evidence ||
			link.Extra["cache"] != f.Extra["cache"] || link.Extra["db"] != f.Extra["db"] ||
			link.Extra["dockerfile"] != f.Extra["dockerfile"]) {
			return
		}
		link = f
	}
	if link == nil || len(m.Services) >= 50 {
		return
	}
	name := link.Extra["cache"]
	if slices.ContainsFunc(m.Services, func(s schema.Service) bool { return s.Name == name }) {
		return
	}
	store := slices.IndexFunc(p.Datastores, func(d ProposedDatastore) bool {
		return d.Name == name && d.Engine == "redis" && !d.Provisionable && d.Evidence == link.Evidence
	})
	decision := slices.IndexFunc(p.Env, func(d EnvDecision) bool {
		return d.Name == link.Value && (d.Class == EnvClassUnknown || d.Name == "REDIS_URL" && d.Class == EnvClassUnset)
	})
	if store < 0 || decision < 0 {
		return
	}
	value := "redis://" + name + ":6379/" + link.Extra["db"]
	used := false
	for i := range m.Services {
		s := &m.Services[i]
		// A different Compose process may use the same image without the cache.
		if !slices.Contains(p.hosts[s.Name], name) && (!rootDockerfile(*s) || byName[s.Name].declaredBy["compose"]) {
			continue
		}
		if s.IsHTTPCron() || serviceBuild(*s).Dockerfile != link.Extra["dockerfile"] || s.Build != nil && s.Build.Image != "" {
			continue
		}
		s.DependsOn = appendUnique(s.DependsOn, name)
		s.Env = append(s.Env, schema.EnvVar{Name: link.Value, Value: value})
		used = true
	}
	if used {
		p.Env[decision] = *newDecision(link.Value, EnvClassValue, "points to the empty Redis service "+name, link.Evidence)
		m.Services = append(m.Services, schema.Service{Name: name, Kind: schema.ServiceWorker,
			Build: &schema.Build{Strategy: schema.BuildImage, Image: p.Datastores[store].Image}})
		p.Datastores = slices.Delete(p.Datastores, store, store+1)
	}
}
