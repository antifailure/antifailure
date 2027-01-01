package check

import (
	"context"
	"crypto/rand"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// For a synthetic pair only. The adapter sets application_name on each
// writer to AF_OVERLAP_TAG + "-" + its decimal actor slot, then connects to
// AF_OVERLAP_PROBE at the write barrier and waits for EOF before committing.
const requireOverlap = "--af-require-overlap"

type overlap string

const (
	unavailable overlap = "unavailable"
	absent      overlap = "not observed"
	concurrent  overlap = "observed"
	waiting     overlap = "observed with a lock wait"
)

// The adapter supplies a synchronization point, never the answer. Bind the
// two backend labels to this fresh copy. Only the category leaves the probe.
func (r *Runner) runWithOverlap(ctx context.Context, s Spec, turns []string) (outcome, overlap) {
	dir, err := os.MkdirTemp("", "af-overlap-")
	if err != nil {
		return r.runOne(ctx, s), unavailable
	}
	defer func() { _ = os.Remove(dir) }()
	s.overlapProbe = filepath.Join(dir, "probe")
	listener, err := net.Listen("unix", s.overlapProbe)
	if err != nil {
		s.overlapProbe = ""
		return r.runOne(ctx, s), unavailable
	}
	s.overlapTag = rand.Text()
	done := make(chan overlap, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			done <- unavailable
			return
		}
		defer func() { _ = conn.Close() }()
		done <- sampleOverlap(ctx, s.overlapTag, turns)
	}()
	raw := r.runOne(ctx, s)
	_ = listener.Close()
	return raw, <-done
}

// A private, operator-selected Unix socket only. Do not inherit PG settings,
// load user startup files or accept a host, query or connection from a check.
func sampleOverlap(ctx context.Context, tag string, turns []string) overlap {
	dir := os.Getenv("AF_OVERLAP_PGDIR")
	if !strings.HasPrefix(dir, "/") || !filepath.IsAbs(dir) || strings.Contains(dir, ",") {
		return unavailable
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return unavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "psql", "-XqAtw", "-h", dir, "-p", "5432", "-U", "af_observer", "-d", "postgres", "-v", "ON_ERROR_STOP=1",
		"-v", "first="+tag+"-"+strings.TrimPrefix(turns[0], "actor-"),
		"-v", "second="+tag+"-"+strings.TrimPrefix(turns[1], "actor-"), "-f", "-")
	cmd.Env = []string{"PGPASSFILE=" + os.DevNull, "PGOPTIONS=-c default_transaction_read_only=on -c search_path=pg_catalog"}
	cmd.Stdin = strings.NewReader(overlapSQL)
	cmd.WaitDelay = time.Second
	output, err := cmd.Output()
	if err != nil {
		return unavailable
	}
	switch string(output) {
	case "wait\n":
		return waiting
	case "both\n":
		return concurrent
	case "one\n":
		return absent
	}
	return unavailable
}

// Both tagged backends must still have distinct transactions and hold write
// locks on the same table. Removing uniqueness can remove the wait without
// removing the overlap. This does not establish which rows were written.
const overlapSQL = `
WITH sessions AS (
 SELECT pid, application_name, backend_xid
 FROM pg_stat_activity
 WHERE datname=current_database() AND backend_type='client backend'
 AND application_name IN (:'first', :'second')
), writers AS (
 SELECT s.*, l.relation
 FROM sessions s JOIN pg_locks l USING(pid)
 JOIN pg_class c ON c.oid=l.relation
 WHERE s.backend_xid IS NOT NULL AND l.granted AND l.locktype='relation'
 AND l.mode='RowExclusiveLock' AND c.relkind IN ('r','p')
)
SELECT CASE
 WHEN (SELECT count(*) FROM sessions) <> 2 OR (SELECT count(DISTINCT application_name) FROM sessions) <> 2 THEN 'unknown'
 WHEN EXISTS (SELECT FROM writers a JOIN writers b USING(relation)
   WHERE a.application_name=:'first' AND b.application_name=:'second'
   AND a.backend_xid<>b.backend_xid)
 THEN CASE WHEN EXISTS (SELECT FROM sessions a, sessions b
   WHERE a.application_name=:'first' AND b.application_name=:'second'
   AND (a.pid=ANY(pg_blocking_pids(b.pid)) OR b.pid=ANY(pg_blocking_pids(a.pid)))) THEN 'wait' ELSE 'both' END
 WHEN (SELECT count(DISTINCT pid) FROM writers)=1 THEN 'one'
 ELSE 'unknown' END;
`

func (o overlap) assess(history []observation, current observation) (string, string) {
	if len(history) == 1 {
		permitted := 0
		for _, actor := range current.ReadyActors {
			if actor.Permitted {
				permitted++
			}
		}
		if current.Verdict != "" || !slices.Contains(current.Facts, contention) || permitted != 2 {
			return VerdictBlocked, "Required PostgreSQL overlap unavailable"
		}
		return current.Verdict, "Required PostgreSQL overlap for two actors"
	}
	if len(history) == 2 {
		return current.Verdict, ""
	}
	if o == "" {
		o = unavailable
	}
	verdict := current.Verdict
	if o != waiting && o != concurrent && verdict != VerdictFail {
		verdict = VerdictBlocked
	}
	return verdict, "Required PostgreSQL overlap " + string(o)
}
