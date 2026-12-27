package detect

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Keep the input tree private. Only the fields selected below may reach a
// finding. Parser diagnostics can quote a whole line including a secret.
type cloudObject map[string]any

func cloudMap(value any) cloudObject {
	switch v := value.(type) {
	case cloudObject:
		return v
	case map[string]any:
		return v
	}
	return nil
}
func (o cloudObject) child(key string) cloudObject { return cloudMap(o[key]) }
func (o cloudObject) str(key string) string        { v, _ := o[key].(string); return v }
func (o cloudObject) list(key string) []any        { v, _ := o[key].([]any); return v }
func (o cloudObject) port(key string) int {
	raw, present := o[key]
	if !present {
		return 0
	}
	n, err := strconv.Atoi(fmt.Sprint(raw))
	if err != nil || n < 1 || n > 65535 {
		return -1
	}
	return n
}

type cloudDetector struct {
	repo *Repo
	file string
	*Result

	sources []string
	// added holds the services that came from a cloud file.
	added map[string]bool
	// unclear holds the names that two cloud files describe differently.
	unclear map[string]bool
}

// Only after normal detection has settled every local service and question.
func (res *Result) addCloud(ctx context.Context, r *Repo) {
	d := cloudDetector{repo: r, Result: res, added: map[string]bool{}, unclear: map[string]bool{}}
	d.sources = applicationDockerfiles(r)
	for _, file := range r.Files() {
		if ctx.Err() != nil {
			break
		}
		ext := path.Ext(file)
		if isExamplePath(file) || (ext != ".json" && !isYAML(file) && ext != ".tf") {
			continue
		}
		src, ok := r.Read(file)
		if !ok {
			continue
		}
		// The file name is printed. Anyone can name a file, so one that reads
		// like a sentence or a link is not repeated.
		d.file = file
		if !showable(file) || !cloudPath.MatchString(file) {
			d.file = "cloud deployment file"
		}
		switch ext {
		case ".tf":
			if bytes.Contains(src, []byte("aws_ecs_task_definition")) ||
				bytes.Contains(src, []byte("google_cloud_run_v2_service")) ||
				bytes.Contains(src, []byte("azurerm_container_app")) {
				d.terraform(src)
			}
		case ".json":
			if !bytes.Contains(src, []byte(`"containerDefinitions"`)) {
				continue
			}
			var task cloudObject
			if json.Unmarshal(src, &task) != nil {
				d.note("ECS task not checked. The JSON could not be read.")
				continue
			}
			if wrapped := task.child("taskDefinition"); wrapped != nil {
				task = wrapped
			}
			if _, ok := task["containerDefinitions"]; ok {
				d.containers(task.str("family"), task["containerDefinitions"], 0, 0)
			}
		default:
			if bytes.Contains(src, []byte("serving.knative.dev/")) ||
				bytes.Contains(bytes.ToLower(src), []byte("microsoft.app/containerapps")) ||
				bytes.Contains(src, []byte("managedEnvironmentId")) ||
				bytes.Contains(src, []byte("targetPort")) && bytes.Contains(src, []byte("properties:")) {
				d.yaml(src)
			}
		}
	}
}

func (d *cloudDetector) note(reason string) {
	d.CloudNotes = append(d.CloudNotes, coverage.Flatten(d.file+": "+reason))
}

func (d *cloudDetector) yaml(src []byte) {
	decoder := yaml.NewDecoder(bytes.NewReader(src))
	for {
		var doc cloudObject
		err := decoder.Decode(&doc)
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil {
			d.note("Service not checked. The YAML could not be read.")
			return
		}
		p := doc.child("properties")
		switch {
		case doc.str("kind") == "Service" && strings.HasPrefix(doc.str("apiVersion"), "serving.knative.dev/"):
			d.containers(doc.child("metadata").str("name"), doc.child("spec").child("template").child("spec")["containers"], 0, cloudRunPort)
		case strings.EqualFold(doc.str("type"), "Microsoft.App/containerApps") || doc.str("type") == "" && p.child("template") != nil && (p.child("configuration") != nil || p["managedEnvironmentId"] != nil):
			d.containers(doc.str("name"), p.child("template")["containers"], p.child("configuration").child("ingress").port("targetPort"), 0)
		}
	}
}

var cloudPath = regexp.MustCompile(`^[a-zA-Z0-9_@+./-]{1,200}$`)
var cloudName = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$`)
var settingName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.]{0,127}$`)

// The name of a process is not evidence that this repository builds it.
// Require one matching folder and one Dockerfile in that folder.
func (d *cloudDetector) dockerfile(image string) string {
	if image == "" || !showable(image) || strings.ContainsAny(image, "$ {}") {
		return ""
	}
	base := path.Base(imageRepository(image))
	match := ""
	for _, file := range d.sources {
		if !strings.EqualFold(base, baseNameFor(dirOf(file), d.repo)) {
			continue
		}
		if match != "" || !showable(file) || !cloudPath.MatchString(file) {
			return ""
		}
		match = file
	}
	return match
}

// A Cloud Run service always has to answer, on this port when it names none.
const cloudRunPort = 8080

func (d *cloudDetector) containers(app string, raw any, target, fallback int) {
	items, _ := raw.([]any)
	if len(items) > 1 {
		fallback = 0
	}
	if len(items) > 1 && target != 0 {
		// The file does not say which container the address belongs to.
		target = -1
	}
	if len(items) == 0 {
		d.note("Container list not checked.")
	}
	for _, item := range items {
		c := cloudMap(item)
		name := c.str("name")
		if name == "" {
			name = app
		}
		if !cloudName.MatchString(name) || !showable(name) {
			d.note("Not added: container name not checked.")
			continue
		}
		name = sanitizeServiceName(name)
		own := false
		for _, key := range []string{"entryPoint", "command", "args"} {
			// An empty list leaves the image's own command in place.
			if list, ok := c[key].([]any); c[key] != nil && c[key] != "" && (!ok || len(list) > 0) {
				own = true
				d.note("The cloud file starts " + name + " with its own command. Add it to antifailure.yaml if the copy needs it too.")
				break
			}
		}
		file := d.dockerfile(c.str("image"))
		if file == "" {
			d.note("Not added: " + name + " has no unique local Dockerfile match.")
			continue
		}
		var settings []string
		for _, key := range []string{"environment", "env", "secrets"} {
			for _, v := range c.list(key) {
				setting := cloudMap(v).str("name")
				if settingName.MatchString(setting) && showable(setting) {
					settings = appendUnique(settings, setting)
				}
			}
		}
		if len(settings) > 0 {
			d.note(name + " settings used in your cloud: " + strings.Join(settings, ", ") + ". Set them if the copy needs them.")
		}
		d.addImage(name, file, c, target, fallback, own)
	}
}

var udpPort = regexp.MustCompile(`(?i)\b\d+(?:-\d+)?/udp\b`)

func (d *cloudDetector) addImage(name, file string, c cloudObject, target, fallback int, own bool) {
	if d.unclear[name] {
		return
	}
	for i, s := range d.Draft.Services {
		same := s.Build != nil && s.Build.Dockerfile == file
		switch {
		case s.Name == name && same:
			// A second file can be the one that gives the port.
			port, ok := cloudPort(nil, c, target)
			switch {
			case !d.added[name] || !ok || port == 0 || port == s.Port:
			case s.Port == 0:
				d.Draft.Services[i].Kind, d.Draft.Services[i].Port = schema.ServiceWeb, port
			default:
				d.Draft.Services = slices.Delete(d.Draft.Services, i, i+1)
				d.unclear[name] = true
				d.note("Not added: " + name + " has a different port in another cloud file.")
			}
			return
		case s.Name == name:
			d.note("Not added: " + name + " has the name of another service.")
			return
		case same:
			d.note("Not added: " + name + " uses the same Dockerfile as " + s.Name + ". If it is a second process, add it to antifailure.yaml.")
			return
		}
	}
	body, ok := d.repo.ReadString(file)
	if !ok || len(d.Draft.Services) >= 50 {
		d.note("Not added: " + name + " was not checked.")
		return
	}
	// An instruction in a discarded build stage cannot start this image.
	lines := logicalLines(body)
	last := -1
	for i, line := range lines {
		if dockerFromRe.MatchString(line) {
			last = i
		}
	}
	if last < 0 {
		d.note("Not added: " + name + " has no build stage.")
		return
	}
	stage := lines[last:]
	for i, line := range stage {
		if dockerExposeRe.MatchString(line) {
			stage[i] = udpPort.ReplaceAllString(line, "")
		}
	}
	df := parseDockerfile(strings.Join(stage, "\n"))
	if df.command == "" {
		d.note("Not added: " + name + " needs CMD or ENTRYPOINT in its Dockerfile.")
		return
	}
	dir := dirOf(file)
	build := &schema.Build{Strategy: schema.BuildDockerfile, Dockerfile: file}
	local, ambiguous, _ := contextFor(dir, parseDockerfile(body).copySources, d.repo)
	if ambiguous {
		d.note("Not added: " + name + " could be built from two folders. Add it to antifailure.yaml with the right one.")
		return
	}
	if local {
		build.Context = dir
	}
	port, ok := cloudPort(df.ports, c, target)
	if !ok {
		// As a worker it would count as started without an answer.
		d.note("Not added: " + name + " has no single port. Write EXPOSE in its Dockerfile.")
		return
	}
	if port == 0 && fallback > 0 {
		port = fallback
	}
	// The image may do nothing useful without that command. Alone it can only
	// help, but it must not stop a project that already starts.
	if own && (port == 0 || len(d.Draft.Services) > 0) {
		d.note("Not added: " + name + " needs that command. Add both to antifailure.yaml.")
		return
	}
	// The checks and the database were settled for a project without this app.
	if len(d.Draft.Checks) > 0 && (len(d.Draft.Services) == 0 || port > 0 && firstWebService(d.Draft.Services) < 0) {
		d.note("Not added: " + name + ", because this project was set up to run its checks only. Add it to antifailure.yaml to start it too.")
		return
	}
	svc := schema.Service{Name: name, Path: dir, Build: build, Kind: schema.ServiceWorker}
	if port > 0 {
		svc.Kind = schema.ServiceWeb
		svc.Port = port
	}
	d.Draft.Services = append(d.Draft.Services, svc)
	d.added[name] = true
}

// cloudPort is the port that answers for the app, or 0 for a process without
// one. It is not ok when the files leave more than one possible answer.
func cloudPort(exposed []int, c cloudObject, target int) (int, bool) {
	port := target
	for _, v := range append(c.list("ports"), c.list("portMappings")...) {
		p := cloudMap(v)
		if strings.EqualFold(p.str("protocol"), "udp") {
			continue
		}
		n := p.port("containerPort")
		if n == 0 {
			n = p.port("container_port")
		}
		if n <= 0 || port != 0 && port != n {
			port = -1
			break
		}
		port = n
	}
	switch {
	case len(exposed) == 0:
		return port, port >= 0
	case port > 0:
		return port, slices.Contains(exposed, port)
	default:
		return exposed[0], len(exposed) == 1
	}
}
