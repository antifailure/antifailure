package fakes

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// Held is one container, network or volume that a Daemon holds.
type Held struct {
	// Kind is containers, networks or volumes, as the Docker API spells it.
	Kind   string
	Name   string
	Labels map[string]string
	// Stopped is a container that does not run.
	Stopped bool
	// Log is what a container wrote.
	Log string
}

// Daemon is a Docker daemon that holds what a test gives it. It lists, inspects
// and removes, and refuses to create. Changes is every request that would have
// changed a real daemon. A daemon that was cut drops every connection.
type Daemon struct {
	URL string

	mu      sync.Mutex
	held    []Held
	changes []string
	asked   []map[string]string
	ports   []string
	lists   int
	cutAt   int
	race    *Held
}

// LosesTheRaceTo makes the next create fail because something else made h first.
func (d *Daemon) LosesTheRaceTo(h Held) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.race = &h
}

// CutAfter makes the daemon stop answering after that many more lists.
func (d *Daemon) CutAfter(lists int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.lists, d.cutAt = 0, lists+1
}

// NewDaemon starts a daemon that stops with the test.
func NewDaemon(t *testing.T, held ...Held) *Daemon {
	t.Helper()
	d := &Daemon{held: held}
	server := httptest.NewServer(d)
	t.Cleanup(server.Close)
	d.URL = server.URL
	return d
}

// Answers makes a daemon that was cut answer again.
func (d *Daemon) Answers() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cutAt = 0
}

// Changes is every request so far that was not a question.
func (d *Daemon) Changes() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string{}, d.changes...)
}

// Asked is the labels of everything it was asked to create.
func (d *Daemon) Asked() []map[string]string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]map[string]string{}, d.asked...)
}

// HostPorts records the loopback bindings in create requests, before any start.
func (d *Daemon) HostPorts() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string{}, d.ports...)
}

// Names is what the daemon still holds.
func (d *Daemon) Names() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	names := []string{}
	for _, h := range d.held {
		names = append(names, h.Name)
	}
	return names
}

// ServeHTTP answers the part of the Docker API that a removal uses.
func (d *Daemon) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cutAt > 0 && d.lists >= d.cutAt-1 {
		panic(http.ErrAbortHandler)
	}
	w.Header().Set("Api-Version", "1.44")
	w.Header().Set("Content-Type", "application/json")
	parts := strings.Split(strings.Trim(req.URL.Path, "/"), "/")
	if strings.HasPrefix(parts[0], "v1.") {
		parts = parts[1:]
	}
	kind, id := parts[0], ""
	if len(parts) > 1 {
		id = parts[1]
	}
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		d.changes = append(d.changes, req.Method+" "+strings.Join(parts, "/"))
	}
	answer := func(status int, body any) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}
	switch {
	case kind == "_ping":
		_, _ = w.Write([]byte("OK"))
	case kind == "images":
		answer(http.StatusOK, map[string]any{"Id": "sha256:image", "Config": map[string]any{}})
	case req.Method == http.MethodGet && (id == "" || id == "json"):
		d.lists++
		d.list(kind, req.URL.Query().Get("filters"), answer)
	case req.Method == http.MethodPost && id == "create":
		var body struct {
			Labels     map[string]string
			HostConfig struct {
				PortBindings map[string][]struct{ HostIP, HostPort string }
			}
		}
		_ = json.NewDecoder(req.Body).Decode(&body)
		d.asked = append(d.asked, body.Labels)
		for _, bindings := range body.HostConfig.PortBindings {
			for _, b := range bindings {
				if b.HostIP == "127.0.0.1" {
					d.ports = append(d.ports, b.HostPort)
				}
			}
		}
		if d.race != nil {
			d.held, d.race = append(d.held, *d.race), nil
			answer(http.StatusConflict, map[string]string{"message": "it already exists"})
			return
		}
		answer(http.StatusInternalServerError, map[string]string{"message": "this daemon creates nothing"})
	default:
		for i, h := range d.held {
			if h.Kind != kind || h.Name != id {
				continue
			}
			if req.Method == http.MethodDelete {
				d.held = append(d.held[:i:i], d.held[i+1:]...)
				w.WriteHeader(http.StatusNoContent)
				return
			}
			if parts[len(parts)-1] == "logs" {
				_, _ = w.Write([]byte(h.Log))
				return
			}
			answer(http.StatusOK, h.inspected())
			return
		}
		answer(http.StatusNotFound, map[string]string{"message": "no such object: " + id})
	}
}

func (d *Daemon) list(kind, filters string, answer func(int, any)) {
	var asked struct {
		Label map[string]bool `json:"label"`
	}
	if filters != "" {
		if err := json.Unmarshal([]byte(filters), &asked); err != nil {
			answer(http.StatusBadRequest, map[string]string{"message": err.Error()})
			return
		}
	}
	found := []map[string]any{}
	for _, h := range d.held {
		matches := h.Kind == kind
		for label := range asked.Label {
			key, value, exact := strings.Cut(label, "=")
			got, has := h.Labels[key]
			matches = matches && has && (!exact || got == value)
		}
		if !matches {
			continue
		}
		found = append(found, map[string]any{
			"Id": h.Name, "Name": h.Name, "Names": []string{"/" + h.Name},
			"Labels": h.Labels, "State": h.state(),
		})
	}
	if kind == "volumes" {
		answer(http.StatusOK, map[string]any{"Volumes": found})
		return
	}
	answer(http.StatusOK, found)
}

func (h Held) state() string {
	if h.Stopped {
		return "exited"
	}
	return "running"
}

func (h Held) inspected() map[string]any {
	if h.Kind != "containers" {
		return map[string]any{"Id": h.Name, "Name": h.Name, "Labels": h.Labels,
			"IPAM": map[string]any{"Config": []map[string]any{{"Subnet": "10.1.0.0/24"}}}}
	}
	return map[string]any{
		"Id": h.Name, "Name": "/" + h.Name,
		"Config": map[string]any{"Labels": h.Labels},
		"State":  map[string]any{"Status": h.state(), "Running": !h.Stopped},
		"NetworkSettings": map[string]any{
			"Ports": map[string]any{"80/tcp": []map[string]string{{"HostIp": "127.0.0.1", "HostPort": "4999"}}},
		},
	}
}
