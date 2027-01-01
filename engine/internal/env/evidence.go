package env

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/codehost"
	"github.com/antifailure/antifailure/engine/internal/controlplane"
	"github.com/antifailure/antifailure/engine/internal/events"
	"github.com/antifailure/antifailure/engine/internal/ghevent"
)

// A run's recordings, sent to the control plane once the run is over.
//
// The runner records a video, a Playwright trace and a screenshot for every
// workflow it drives, into the environment's artifacts directory, and until
// this file they never left it. On a developer's machine that is fine, the
// files are there to open. On a CI runner it is not: the runner is discarded
// with everything on it, and the person sent a link to a failed run had a
// verdict and no way to see why.
//
// So when this run reports to a control plane, each workflow's evidence is
// uploaded after the run, and the run's page in the console shows it. Whether
// that happens is the ORGANIZATION's decision, made in the console and refused
// by the control plane until it is made, because these are recordings of an
// application and the data boundary has always said they stay where the run
// happened. This side adds one more refusal of its own: AF_ARTIFACTS=local
// keeps them here whatever the organization decided, for a machine that must
// never send one.

// ArtifactsEnv is the variable that keeps a run's recordings on this machine.
const ArtifactsEnv = "AF_ARTIFACTS"

// The most bytes each kind may be, matching what the control plane accepts, so
// a file it would refuse is never read and sent to be refused.
var evidenceLimits = map[string]int64{
	"video":      64 << 20,
	"trace":      64 << 20,
	"screenshot": 8 << 20,
}

// evidenceTypes are the content types each kind may be, by file extension.
var evidenceTypes = map[string]map[string]string{
	"video": {".webm": "video/webm", ".mp4": "video/mp4"},
	"trace": {".zip": "application/zip"},
	// PNG only. The runner writes every workflow screenshot as a PNG, and the
	// only JPEG it ever makes is a live view frame, which must never reach the
	// control plane. The boundary test in internal/live refuses the JPEG
	// content type anywhere in this package for that reason, and it scans
	// comments too, so this one does not name the type or the test.
	"screenshot": {".png": "image/png"},
}

// evidenceFile is one file a workflow recorded, checked and ready to send.
type evidenceFile struct {
	workflow    string
	kind        string
	path        string
	contentType string
	size        int64
	// result is which of the run's results the file is of, and order where it
	// comes in the queue.
	result, order int
	// verdict is what the workflow came to.
	verdict string
}

// evidenceSleep waits between attempts. A variable so a test does not wait in
// real time for a control plane that asked it to.
var evidenceSleep = func(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// getenv reads this command's environment, through the orchestrator's own
// reader when it was given one.
func (o *Orchestrator) getenv(name string) string {
	if o.opts.Getenv != nil {
		return o.opts.Getenv(name)
	}
	return os.Getenv(name)
}

// uploadEvidence sends the run's recordings and returns what to tell the
// person about them, or nothing when there is nothing to say: a run that
// reports to no control plane has no recordings to send anywhere, and that is
// the ordinary state of a developer's machine rather than news.
func (o *Orchestrator) uploadEvidence(
	ctx context.Context, s *session, runID, artifactsDir string, report *TestReport,
) []string {
	if s == nil || s.tel == nil || report == nil {
		return nil
	}
	client := s.tel.ControlPlane()
	if client == nil {
		return nil
	}
	if strings.EqualFold(strings.TrimSpace(o.getenv(ArtifactsEnv)), "local") {
		return []string{fmt.Sprintf(
			"the run's recordings stayed on this machine because %s=local", ArtifactsEnv)}
	}

	// A fork's code decides what its pages show, and nothing it shows is kept.
	pr, err := ghevent.Read(o.getenv)
	if err != nil {
		return []string{"the run's recordings stayed on this machine, because the pull request's event " +
			"could not be read: " + o.opts.Redactor.String(err.Error())}
	}
	if pr != nil && pr.FromFork() {
		return []string{"the run's recordings stayed on this machine, because this pull request comes from a fork"}
	}
	// The event is GitHub's alone. On GitHub Actions it has answered already, and
	// the variables there never say whose code it is.
	if job := codehost.Read(o.getenv); job.System != codehost.GitHubActions && job.MayBeFork() {
		if job.Origin == codehost.OriginUnknown {
			return []string{fmt.Sprintf("the run's recordings stayed on this machine, because %s did not say "+
				"whether this %s comes from a fork", job.System, job.Noun())}
		}
		return []string{fmt.Sprintf("the run's recordings stayed on this machine, because this %s comes from a fork", job.Noun())}
	}

	files, skipped := collectEvidence(artifactsDir, report.Results)
	if len(files) == 0 {
		return skipped
	}

	// The run's own events first. The control plane files a recording under
	// the run those events created, and refuses one for a run it has not heard
	// of; a flush now is the difference between one round of uploads and one
	// round of being told to wait.
	flushCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	_ = s.tel.FlushControlPlane(flushCtx)
	cancel()

	var (
		sent, sentBytes int64
		workflows       = map[string]bool{}
		notes           = skipped
		networkFailures int
		// tooBig is the size of the smallest file there was no room for, and left
		// is how many were not sent for that reason.
		tooBig int64
		left   int
		// full is why, in the control plane's words, and room is what there was
		// none left for: everything, or only what passed.
		full, room string
	)
	for _, f := range files {
		if tooBig > 0 && f.size >= tooBig {
			left++
			continue
		}
		stored, err := o.sendEvidence(ctx, s, client, runID, f)
		if err == nil {
			networkFailures = 0
			sent++
			sentBytes += stored.SizeBytes
			workflows[f.workflow] = true
			if f.kind == "video" {
				r := &report.Results[f.result]
				r.Watch = watchLink(stored.Watch, r.Evidence.FailedAt)
			}
			o.event(s, events.ArtifactStored,
				fmt.Sprintf("the %s for %s was uploaded", f.kind, f.workflow),
				append(o.runFields(runID, "workflows"),
					events.F("artifact_id", stored.ID),
					events.F("workflow", f.workflow),
					events.F("artifact_kind", f.kind),
					events.F("size_bytes", stored.SizeBytes),
					events.F("sha256", stored.SHA256),
				)...)
			continue
		}
		var refused *controlplane.ArtifactRefused
		if errors.As(err, &refused) {
			networkFailures = 0
			if refused.Code == controlplane.ArtifactQuota {
				// About this file's size as much as about the organization: a
				// smaller one may still fit, and the ones that matter most came
				// first.
				tooBig = f.size
				if left == 0 {
					full, room = refused.Message, "the storage for recordings is full"
					if f.verdict == "pass" {
						room = "there is no more room for recordings of workflows that passed"
					}
				}
				left++
				continue
			}
			if refused.Final() {
				// About the organization, not the file, so every file after
				// this one would be refused the same way. Said once.
				notes = append(notes, finalRefusal(refused))
				break
			}
			notes = append(notes, fmt.Sprintf("the %s for %s was not uploaded: %s",
				f.kind, f.workflow, o.opts.Redactor.String(refused.Message)))
			continue
		}
		networkFailures++
		notes = append(notes, fmt.Sprintf("the %s for %s was not uploaded: %s",
			f.kind, f.workflow, o.opts.Redactor.String(err.Error())))
		if networkFailures >= 2 {
			// Two in a row is a control plane that cannot be reached, and
			// another thirty files would be thirty more of the same line.
			notes = append(notes, "the remaining recordings were not sent, because the control "+
				"plane could not be reached twice in a row; they are still on this machine")
			break
		}
	}

	if left > 0 {
		notes = append(notes, fmt.Sprintf("%s, so %d of %d stayed on the machine that ran this: %s",
			room, left, len(files), o.opts.Redactor.String(full)))
	}
	if sent > 0 {
		// The artifact.stored events are the timeline's record of the uploads,
		// and they are only worth emitting if they arrive.
		flushCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		_ = s.tel.FlushControlPlane(flushCtx)
		cancel()
		notes = append([]string{fmt.Sprintf(
			"uploaded %d recording(s) for %d workflow(s), %s, to the control plane; the run's page "+
				"in the console shows them", sent, len(workflows), humanBytes(sentBytes))}, notes...)
	}
	return notes
}

// sendEvidence uploads one file, waiting out the refusals that say to wait.
func (o *Orchestrator) sendEvidence(
	ctx context.Context, s *session, client *controlplane.Client, runID string, f evidenceFile,
) (controlplane.StoredArtifact, error) {
	digest, err := fileDigest(f.path, f.size)
	if err != nil {
		return controlplane.StoredArtifact{}, err
	}
	const attempts = 4
	for attempt := 1; ; attempt++ {
		file, err := os.Open(f.path)
		if err != nil {
			return controlplane.StoredArtifact{}, err
		}
		stored, err := client.UploadArtifact(ctx, controlplane.ArtifactUpload{
			EnvID: o.envID, RunID: runID, Kind: f.kind, Workflow: f.workflow,
			Verdict: f.verdict, ContentType: f.contentType, Size: f.size, SHA256: digest,
		}, io.LimitReader(file, f.size))
		_ = file.Close()
		var refused *controlplane.ArtifactRefused
		if err == nil || !errors.As(err, &refused) || !refused.Retryable() || attempt >= attempts {
			return stored, err
		}
		if refused.Code == controlplane.ArtifactRunNotRecorded {
			// The run's events may still be in the sink. Sending them is what
			// the control plane is waiting for.
			flushCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			_ = s.tel.FlushControlPlane(flushCtx)
			cancel()
		}
		wait := refused.RetryAfter
		if wait <= 0 || wait > 30*time.Second {
			wait = time.Duration(attempt) * 2 * time.Second
		}
		if err := evidenceSleep(ctx, wait); err != nil {
			return controlplane.StoredArtifact{}, err
		}
	}
}

// finalRefusal is the sentence for a refusal that ends the uploads.
func finalRefusal(r *controlplane.ArtifactRefused) string {
	switch r.Code {
	case controlplane.ArtifactUploadsDisabled:
		return "the run's recordings stayed on this machine: this organization has not turned on " +
			"artifact storage. An administrator can turn it on in the console under Settings, Artifacts"
	default:
		return "the run's recordings were not uploaded: " + r.Message
	}
}

// collectEvidence lists the files the run's results name that may be sent,
// and says why each of the others may not.
//
// A path is sent only if it resolves, symlinks and all, to a regular file
// inside this environment's artifacts directory. The paths come out of the
// runner's own report, and a report is a file on disk: a path in it that
// named ~/.ssh/id_ed25519 must not become an upload because it was written
// where a screenshot's name belongs.
func collectEvidence(artifactsDir string, results []WorkflowResult) ([]evidenceFile, []string) {
	root, err := filepath.EvalSymlinks(artifactsDir)
	if err != nil {
		return nil, []string{"the run's recordings were not uploaded: its artifacts directory " +
			"could not be read"}
	}
	var (
		all   []evidenceFile
		out   []evidenceFile
		notes []string
		seen  = map[string]bool{}
	)
	for i, r := range results {
		for _, item := range []struct{ kind, path string }{
			{"video", r.Evidence.Video},
			{"trace", r.Evidence.Trace},
			{"screenshot", r.Evidence.Screenshot},
		} {
			if strings.TrimSpace(item.path) == "" {
				continue
			}
			f, why := checkEvidence(root, r.Workflow, item.kind, item.path)
			if why != "" {
				notes = append(notes, fmt.Sprintf("the %s for %s was not uploaded: %s", item.kind, r.Workflow, why))
				continue
			}
			f.result, f.order, f.verdict = i, evidenceOrder(r.Outcome.Verdict, item.kind), r.Outcome.Verdict
			all = append(all, f)
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].order < all[j].order })
	for _, f := range all {
		// One slot per workflow and kind is what the control plane keeps. A
		// workflow run as several people has a file for each, and the one that
		// failed is the one to see.
		key := f.workflow + "\x00" + f.kind
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, f)
	}
	return out, notes
}

// evidenceOrder is what is sent first when there may not be room for all of it:
// the pictures of what failed, then those of what gave no clear answer, then the
// traces of both, which are the largest and which nobody can watch. Everything of
// a workflow that passed comes after that, so it is never in the way.
func evidenceOrder(verdict, kind string) int {
	rank := map[string]int{"video": 0, "screenshot": 1}
	picture, isPicture := rank[kind]
	switch {
	case verdict == "pass" && isPicture:
		return 6 + picture
	case verdict == "pass":
		return 8
	case verdict == "fail" && isPicture:
		return picture
	case verdict == "fail":
		return 4
	case isPicture:
		return 2 + picture
	default:
		return 5
	}
}

// watchLink is the address a report offers for a stored video, or nothing when
// the control plane named none. It goes into a pull request comment, so it is
// taken apart and built again rather than passed on.
func watchLink(page string, failedAt *float64) string {
	u, err := url.Parse(page)
	if err != nil || u.Host == "" || u.User != nil || strings.ContainsAny(page, "()<>[]\"\\ \t\n") {
		return ""
	}
	if u.Scheme != "https" && (u.Scheme != "http" || u.Hostname() != "localhost") {
		return ""
	}
	q := u.Query()
	if failedAt != nil {
		q.Set("at", strconv.FormatFloat(*failedAt, 'f', 1, 64))
	}
	u.RawQuery, u.Fragment = q.Encode(), ""
	return u.String()
}

func checkEvidence(root, workflow, kind, path string) (evidenceFile, string) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return evidenceFile{}, "the file is not there any more"
	}
	rel, err := filepath.Rel(root, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return evidenceFile{}, "it is outside this environment's artifacts directory, so it is not sent"
	}
	info, err := os.Lstat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return evidenceFile{}, "it is not a regular file"
	}
	if info.Size() == 0 {
		return evidenceFile{}, "it is empty"
	}
	if limit := evidenceLimits[kind]; info.Size() > limit {
		return evidenceFile{}, fmt.Sprintf("it is %s and a %s may be at most %s",
			humanBytes(info.Size()), kind, humanBytes(limit))
	}
	contentType, ok := evidenceTypes[kind][strings.ToLower(filepath.Ext(resolved))]
	if !ok {
		return evidenceFile{}, fmt.Sprintf("a %s cannot be a %s file", kind, filepath.Ext(resolved))
	}
	return evidenceFile{
		workflow: workflow, kind: kind, path: resolved, contentType: contentType, size: info.Size(),
	}, ""
}

// fileDigest is the SHA-256 of a file, read once, and refused if the file is
// no longer the size it was when it was checked.
func fileDigest(path string, size int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", err
	}
	if n != size {
		return "", fmt.Errorf("%s changed size while it was being read", filepath.Base(path))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// humanBytes renders a size the way a person reads one.
func humanBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/float64(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/float64(1<<10))
	default:
		return fmt.Sprintf("%d bytes", n)
	}
}
