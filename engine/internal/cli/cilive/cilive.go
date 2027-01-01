// Package cilive is where the whole of af ci runs on real copies of a small project. Each
// run takes minutes, and the build machines share out packages, so these do not wait
// behind the tests of the command line, which use the same project.
package cilive

import (
	"bytes"
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/client"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// Manifest is a page and a worker. Its name is Name, which a test replaces, because two
// projects of one name on one machine are in each other's way.
const Manifest = `version: 1
name: ` + Name + `
services:
  - name: api
    kind: web
    path: .
    port: 3000
    health_path: /index.html
    command: exec httpd -f -p 3000 -h /www
    build: {strategy: dockerfile, dockerfile: Dockerfile}
` + Worker + `terminal_workflows:
  - name: orders-answer
    description: Ask for the orders and read that there are none.
    command: sh
    args: ["-c", "sleep 4; curl -s $AF_BASE_URL/cgi-bin/orders"]
    expect: ['"no orders"']
ui: {enabled: false}
`

// Name and Worker are the parts of Manifest that a test can replace.
const (
	Name   = "crash-live-test"
	Worker = `  - name: worker
    kind: worker
    path: .
    command: exec sh /app/worker.sh
    build: {strategy: dockerfile, dockerfile: Dockerfile}
`
)

// Dockerfile builds both services.
const Dockerfile = `FROM busybox:1.36@sha256:73aaf090f3d85aa34ee199857f03fa3a95c8ede2ffd4cc2cdb5b94e566b11662
COPY orders account /www/cgi-bin/
COPY worker.sh /app/worker.sh
RUN echo ok > /www/index.html && chmod +x /www/cgi-bin/*
`

// The two pages when nothing is wrong with them. Only the access probe opens an
// account, as nobody. The base is probed too.
const (
	HealthyOrders  = "#!/bin/sh\necho 'served with 0 errors, no panic' >/proc/1/fd/2\nprintf 'content-type: text/plain\\r\\n\\r\\nno orders\\n'\n"
	HealthyAccount = "#!/bin/sh\nprintf 'content-type: text/plain\\r\\n\\r\\nsign in first\\n'\n"
)

// Finding is the part of a finding that these tests read.
type Finding struct {
	Rule, Level, Title, Detail, Quoted, Where string
	NotChecked                                bool `json:"not_checked"`
}

// Report is the part of a report that these tests read.
type Report struct {
	Findings    []Finding           `json:"findings"`
	PageChanges []report.PageChange `json:"page_changes"`
	Unfinished  []report.Unfinished `json:"unfinished"`
	Conclusion  *report.Conclusion  `json:"conclusion"`
	Notes       []string
	Workflows   []report.Workflow
}

// Buffer is a writer that a goroutine of the run and the test can both touch.
type Buffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *Buffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *Buffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// NeedDaemon skips without a daemon, and fails where one is promised.
func NeedDaemon(t *testing.T) {
	t.Helper()
	if os.Getenv("AF_SKIP_DOCKER") != "" {
		t.Skip("skipped: AF_SKIP_DOCKER is set")
	}
	missing := t.Skipf
	if os.Getenv("AF_REQUIRE_DOCKER") != "" {
		missing = t.Fatalf
	}
	docker, err := dockerutil.Client()
	if err != nil {
		missing("no Docker daemon: %v", err)
	}
	defer func() { _ = docker.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if _, err := docker.Ping(ctx, client.PingOptions{}); err != nil {
		missing("the Docker daemon did not answer: %v", err)
	}
}
