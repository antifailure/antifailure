package env

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/clock"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/lock"
	"github.com/antifailure/antifailure/engine/internal/privatefs"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// defaultOwnerTTL is how long an owner record stays valid when the manifest has no
// runtime block to say otherwise. Without it, a record would carry no expiry and a
// checkout on another host would refuse the branch forever.
const defaultOwnerTTL = 24 * time.Hour

// ownerExpirySkew is the margin added to an owner's expiry before another machine
// may reset its branch. Two machines' clocks disagree by a few minutes, and a reset
// inside that margin could destroy a branch that is still in use.
const ownerExpirySkew = 15 * time.Minute

// ownerPolicyInput carries all inputs needed to decide what to do with an existing branch.
type ownerPolicyInput struct {
	Existing                  provider.ExistingBranch
	Self                      provider.OwnerRecord
	Now                       time.Time
	Registry                  map[string]ownerRegistryEntry
	LockAlive                 func(lockPath string) bool
	EnvironmentHasResources   func(ctx context.Context) bool
	JournalHasCommittedBranch bool
	TTLExpiry                 func(created time.Time) time.Time
}

// ownerRegistryEntry maps an owner hash to its checkout and lock paths.
type ownerRegistryEntry struct {
	CheckoutPath string
	LockPath     string
}

// ownerDecision is the result of deciding what to do with an existing branch.
type ownerDecision struct {
	Reset bool
	Line  string
	Err   error
	// Superseded is set on a refusal because another job or run of the same CI
	// workflow owns the branch now. Its teardown is quietly a no-op.
	Superseded bool
	// OlderRun is set only on the Reset of a branch that an earlier run of the same
	// CI workflow left. That run may still be using the database, so a teardown
	// that did not take the database over must not delete it.
	OlderRun bool
	// FamilyExpired is set only on the Reset of a dead record of the same CI
	// workflow that passed its expiry plus the skew margin.
	FamilyExpired bool
}

// decideExistingBranch applies the owner policy to an existing branch.
// It returns a decision: reset (with optional line to print) or refuse (with a coded error).
// Fail closed: any doubt results in a refusal with AF-DB-051.
func decideExistingBranch(ctx context.Context, in ownerPolicyInput) ownerDecision {
	existing := in.Existing
	self := in.Self
	now := in.Now

	// Fail closed: without an owner hash this checkout cannot prove it owns anything.
	if in.Self.OwnerHash == "" {
		return ownerDecision{
			Reset: false,
			Line:  "",
			Err:   aferrors.Coded(aferrors.AFDB051, "checkout", "unknown", "expiry", "unknown"),
		}
	}

	// Case 1: branch has an owner and it matches this checkout
	if existing.HasOwner && existing.Owner.OwnerHash == self.OwnerHash {
		return ownerDecision{Reset: true, Line: "", Err: nil}
	}

	// Case 1b: the branch belongs to another job or run of the same CI workflow on
	// the same ref. Each run of one workflow is a new runner, so this is decided by
	// the run and the attempt, never by the host or the expiry: a later run or a
	// later attempt takes over at once, and anything else is refused. An owner
	// whose run cannot be read is never ordered, so it is refused.
	if self.Family != "" && existing.HasOwner && existing.Owner.Family == self.Family {
		if self.RunID > 0 && existing.Owner.RunID > 0 &&
			(existing.Owner.RunID < self.RunID ||
				(existing.Owner.RunID == self.RunID && existing.Owner.Attempt < self.Attempt)) {
			line := "A database left by an earlier run of this workflow was found and reset."
			return ownerDecision{Reset: true, Line: line, Err: nil, OlderRun: true}
		}
		// A newer run's record that died must not refuse forever: past its expiry
		// plus the skew margin it is reclaimed, as an other machine's record is. A
		// record with no expiry says nothing about when it ends, so it is refused.
		if !existing.Owner.Expires.IsZero() && !now.Before(existing.Owner.Expires.Add(ownerExpirySkew)) {
			line := "A database left by another run of this workflow had passed its expiry, so it was reset."
			return ownerDecision{Reset: true, Line: line, Err: nil, FamilyExpired: true}
		}
		expiry := "unknown"
		if !existing.Owner.Expires.IsZero() {
			expiry = existing.Owner.Expires.Format(time.RFC3339)
		}
		return ownerDecision{
			Reset:      false,
			Line:       "",
			Err:        aferrors.Coded(aferrors.AFDB051, "checkout", "another job or run of this workflow, which is using this app copy's database", "expiry", expiry),
			Superseded: true,
		}
	}

	// Case 2: branch has an owner, same host hash, different owner hash
	if existing.HasOwner && existing.Owner.HostHash == self.HostHash && existing.Owner.OwnerHash != self.OwnerHash {
		entry, ok := in.Registry[existing.Owner.OwnerHash]
		if !ok {
			// No registry entry, so the owner's lock cannot be seen. The owner's
			// record is then the only evidence, and it is trusted only as far as its
			// expiry: refuse until the expiry plus the skew margin has passed, and
			// refuse forever when there is no expiry to wait for.
			expiry := existing.Owner.Expires
			if expiry.IsZero() {
				return ownerDecision{
					Reset: false,
					Line:  "",
					Err:   aferrors.Coded(aferrors.AFDB051, "checkout", "another checkout on this machine", "expiry", "unknown"),
				}
			}
			if now.Before(expiry.Add(ownerExpirySkew)) {
				return ownerDecision{
					Reset: false,
					Line:  "",
					Err:   aferrors.Coded(aferrors.AFDB051, "checkout", "another checkout on this machine", "expiry", expiry.Format(time.RFC3339)),
				}
			}
			// The owner's expiry has passed, but its environment still has resources
			// on this machine: something may still be running on them.
			if in.EnvironmentHasResources != nil && in.EnvironmentHasResources(ctx) {
				return ownerDecision{
					Reset: false,
					Line:  "",
					Err:   aferrors.Coded(aferrors.AFDB051, "checkout", "another checkout on this machine", "expiry", expiry.Format(time.RFC3339)),
				}
			}
			line := "The database left by an earlier checkout on this machine had passed its expiry, so it was reset."
			return ownerDecision{Reset: true, Line: line, Err: nil}
		}

		// Check liveness via lock and/or environment resources
		lockAlive := in.LockAlive(entry.LockPath)
		envAlive := in.EnvironmentHasResources(ctx)

		if lockAlive || envAlive {
			expiry := existing.Owner.Expires
			var expiryStr string
			if !expiry.IsZero() {
				expiryStr = expiry.Format(time.RFC3339)
			} else {
				expiryStr = "unknown"
			}
			return ownerDecision{
				Reset: false,
				Line:  "",
				Err:   aferrors.Coded(aferrors.AFDB051, "checkout", entry.CheckoutPath, "expiry", expiryStr),
			}
		}

		// Both gone: reset with message
		line := fmt.Sprintf("The database left by another checkout of this project (%s) was no longer in use, so it was reset.", entry.CheckoutPath)
		return ownerDecision{Reset: true, Line: line, Err: nil}
	}

	// Case 3: branch has an owner on a different host
	if existing.HasOwner && existing.Owner.HostHash != self.HostHash {
		expiry := existing.Owner.Expires
		// Zero expiry on another host's branch: treat as not expired (fail closed)
		if expiry.IsZero() {
			return ownerDecision{
				Reset: false,
				Line:  "",
				Err:   aferrors.Coded(aferrors.AFDB051, "checkout", "another machine", "expiry", "unknown"),
			}
		}
		// Inside the skew margin the other machine may still be live: refuse.
		if now.Before(expiry.Add(ownerExpirySkew)) {
			return ownerDecision{
				Reset: false,
				Line:  "",
				Err:   aferrors.Coded(aferrors.AFDB051, "checkout", "another machine", "expiry", expiry.Format(time.RFC3339)),
			}
		}
		// At or after expiry plus the skew margin: reset with message
		line := "The database left by another machine had passed its expiry, so it was reset."
		return ownerDecision{Reset: true, Line: line, Err: nil}
	}

	// Case 4: no owner recorded (legacy branch)
	if !existing.HasOwner {
		// The journal record is the stronger signal, so it still wins.
		if in.JournalHasCommittedBranch {
			line := "A leftover database for this app copy was found and reset."
			return ownerDecision{Reset: true, Line: line, Err: nil}
		}

		created := existing.Branch.CreatedAt
		// Without a creation time the TTL cannot be judged, so refuse.
		if created.IsZero() {
			return ownerDecision{
				Reset: false,
				Line:  "",
				Err:   aferrors.Coded(aferrors.AFDB051, "checkout", "a checkout that did not record its owner", "expiry", "unknown"),
			}
		}
		ttlExpiry := in.TTLExpiry(created)

		// At or after the TTL plus the skew margin, reset: the same edge as for an
		// owner record's expiry.
		if !now.Before(ttlExpiry.Add(ownerExpirySkew)) {
			line := "A leftover database for this app copy was found and reset."
			return ownerDecision{Reset: true, Line: line, Err: nil}
		}

		// Refuse with legacy checkout description and TTL expiry
		return ownerDecision{
			Reset: false,
			Line:  "",
			Err:   aferrors.Coded(aferrors.AFDB051, "checkout", "a checkout that did not record its owner", "expiry", ttlExpiry.Format(time.RFC3339)),
		}
	}

	// Should not reach here, but fail closed if we do
	return ownerDecision{
		Reset: false,
		Line:  "",
		Err:   aferrors.Coded(aferrors.AFDB051, "checkout", "unknown", "expiry", "unknown"),
	}
}

// ownerRegistryPath returns the path to the per-user owner registry file.
func ownerRegistryPath() (string, error) {
	configDir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("branchowner: user config dir: %w", err)
	}
	regDir := filepath.Join(configDir, "antifailure")
	if err := os.MkdirAll(regDir, 0o700); err != nil {
		return "", fmt.Errorf("branchowner: create registry dir: %w", err)
	}
	return filepath.Join(regDir, "owners.json"), nil
}

// recordOwner records an owner entry in the registry atomically.
// Directory mode 0700, file mode 0600. The new contents go to a uniquely named
// temp file (so a stale temp file can never block a later writer) and are
// renamed over the registry. Read-modify-write runs under an exclusive lock on
// a sidecar .lock file, using the portable lock package so it builds on Windows.
func recordOwner(ctx context.Context, path string, ownerHash string, e ownerRegistryEntry) error {
	regDir := filepath.Dir(path)
	if err := os.MkdirAll(regDir, 0o700); err != nil {
		return fmt.Errorf("branchowner: create registry dir: %w", err)
	}

	l, err := lock.AcquireWithin(ctx, path+".lock", clock.New(), "af owner registry", 30*time.Second)
	if err != nil {
		return fmt.Errorf("branchowner: lock registry: %w", err)
	}
	defer func() { _ = l.Release() }()

	// Read existing registry
	reg, err := readOwnerRegistry(path)
	if err != nil {
		// A registry nobody can read must not stop every later run. It is set
		// aside and a new one started: the entries lost only make another
		// checkout's lookup of its owner fail, and a failed lookup is a
		// refusal, never a reset.
		if renameErr := os.Rename(path, path+".corrupt"); renameErr != nil {
			return err
		}
		reg = make(map[string]ownerRegistryEntry)
	}

	// Update entry
	reg[ownerHash] = e

	// Write atomically via a unique temp file + rename. CreateTemp makes the file 0600.
	f, err := os.CreateTemp(regDir, "owners-*.tmp")
	if err != nil {
		return fmt.Errorf("branchowner: create temp registry: %w", err)
	}
	tmpPath := f.Name()
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	if err := enc.Encode(reg); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("branchowner: encode registry: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("branchowner: close temp registry: %w", err)
	}
	if err := privatefs.Replace(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("branchowner: rename registry: %w", err)
	}

	return nil
}

// readOwnerRegistry reads the owner registry from disk without taking a lock.
// Writes are atomic renames, so a read sees either the whole old file or the whole new one.
// Returns an empty map if the file does not exist.
// Returns an error if the file exists but is corrupt.
func readOwnerRegistry(path string) (map[string]ownerRegistryEntry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return make(map[string]ownerRegistryEntry), nil
		}
		return nil, fmt.Errorf("branchowner: read registry: %w", err)
	}
	var reg map[string]ownerRegistryEntry
	if err := json.Unmarshal(data, &reg); err != nil {
		return nil, fmt.Errorf("branchowner: parse registry: %w", err)
	}
	if reg == nil {
		reg = make(map[string]ownerRegistryEntry)
	}
	return reg, nil
}

// digest12 returns the first 12 hex characters of sha256(s).
// It is named digest12 because package env already has a shortHash helper.
func digest12(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:12]
}

// machineIDRetries is how many times machineID reads a machine-id file that another
// process has just created but not yet written. A variable so tests can shorten it.
var machineIDRetries = 20

// machineIDRetryWait is the pause between those reads.
const machineIDRetryWait = 10 * time.Millisecond

// machineID returns the stable per-user machine identifier. It is kept in a
// machine-id file beside the owner registry, so it does not change when the
// network changes the hostname. The file is created once, with an exclusive
// create, so concurrent first use agrees on one id.
func machineID(registryPath string) (string, error) {
	dir := filepath.Dir(registryPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("branchowner: create machine id dir: %w", err)
	}
	path := filepath.Join(dir, "machine-id")

	readID := func() (string, error) {
		data, err := os.ReadFile(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return "", nil
			}
			return "", fmt.Errorf("branchowner: read machine id: %w", err)
		}
		return strings.TrimSpace(string(data)), nil
	}

	id, err := readID()
	if err != nil {
		return "", err
	}
	if id != "" {
		return id, nil
	}

	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("branchowner: generate machine id: %w", err)
	}
	id = hex.EncodeToString(raw)

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		if _, err := f.WriteString(id); err != nil {
			_ = f.Close()
			return "", fmt.Errorf("branchowner: write machine id: %w", err)
		}
		if err := f.Close(); err != nil {
			return "", fmt.Errorf("branchowner: close machine id: %w", err)
		}
		return id, nil
	}
	if !errors.Is(err, os.ErrExist) {
		return "", fmt.Errorf("branchowner: create machine id: %w", err)
	}

	// Another process created the file first. Read its id, waiting while it is still empty.
	for attempt := 0; attempt < machineIDRetries; attempt++ {
		if attempt > 0 {
			time.Sleep(machineIDRetryWait)
		}
		got, err := readID()
		if err != nil {
			return "", err
		}
		if got != "" {
			return got, nil
		}
	}
	return "", fmt.Errorf("branchowner: machine id file %s is empty", path)
}

// readMachineIDFile reads the operating system's machine id files for the fallback
// identity. A variable so tests can fake the files.
var readMachineIDFile = os.ReadFile

// platformMachineID returns the operating system's own machine identifier, or ""
// when there is none it can read. A variable so tests can fake it without running
// a program.
var platformMachineID = defaultPlatformMachineID

// platformIDTimeout bounds the one program run that reads the platform id, so a
// machine that is slow to answer cannot hold up a checkout.
const platformIDTimeout = 3 * time.Second

// ioregPath is the absolute path of ioreg, which macOS ships in /usr/sbin. Running
// it by its path means a PATH entry that another program shadows cannot answer.
const ioregPath = "/usr/sbin/ioreg"

// defaultPlatformMachineID reads the macOS platform UUID from ioreg. Elsewhere, and
// on any error, it returns "": the caller then names the machine without it. The
// id is never logged.
func defaultPlatformMachineID() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), platformIDTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, ioregPath, "-rd1", "-c", "IOPlatformExpertDevice").Output()
	if err != nil {
		return ""
	}
	return parseIOPlatformUUID(string(out))
}

// parseIOPlatformUUID returns the value of the IOPlatformUUID line in ioreg's
// output, such as `"IOPlatformUUID" = "4E1F...A5B"`, trimmed. It returns "" when no
// such line has a value.
func parseIOPlatformUUID(output string) string {
	for _, line := range strings.Split(output, "\n") {
		if !strings.Contains(line, "IOPlatformUUID") {
			continue
		}
		_, value, found := strings.Cut(line, "=")
		if !found {
			continue
		}
		id := strings.TrimSpace(strings.Trim(strings.TrimSpace(value), `"`))
		if id != "" {
			return id
		}
	}
	return ""
}

// fallbackMachine names this machine when the per user machine id cannot be kept.
// The first machine id file with a non-empty value makes the name distinctive:
// the value is digested into it, so two machines with the same hostname still
// differ. With no such file the name is the hostname alone, which another machine
// may share, and distinctive is false.
func fallbackMachine(readFile func(string) ([]byte, error), hostname string) (mid string, distinctive bool) {
	for _, path := range []string{"/etc/machine-id", "/var/lib/dbus/machine-id"} {
		data, err := readFile(path)
		if err != nil {
			continue
		}
		id := strings.TrimSpace(string(data))
		if id == "" {
			continue
		}
		return "nohome|" + digest12(id) + "|" + hostname, true
	}
	if id := strings.TrimSpace(platformMachineID()); id != "" {
		return "nohome|" + digest12(id) + "|" + hostname, true
	}
	return "nohome|" + hostname, false
}

// unknownHash returns a new random 12 hex character value. An unknown checkout uses
// it for both its owner and its host, so no existing branch can match it.
func unknownHash() (string, error) {
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("branchowner: generate identity: %w", err)
	}
	return digest12(hex.EncodeToString(raw)), nil
}

// ownerHashFor computes the owner hash from a checkout path and machine id.
// Returns the first 12 hex characters of sha256(checkoutPath + "|" + machine).
func ownerHashFor(checkoutPath, machine string) string {
	return digest12(checkoutPath + "|" + machine)
}

// hostHashFor computes the host hash from a machine id.
// Returns the first 12 hex characters of sha256(machine).
func hostHashFor(machine string) string {
	return digest12(machine)
}

// lockBranchDecision takes the exclusive lock that serializes "look at the existing
// branch, decide, then create or reset" for one environment, between processes on
// this machine. The returned release func must be called when that work is done.
func lockBranchDecision(ctx context.Context, registryPath, envID string) (release func(), err error) {
	dir := filepath.Dir(registryPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("branchowner: create lock dir: %w", err)
	}
	lockPath := filepath.Join(dir, "branch-"+digest12(envID)+".lock")
	l, err := lock.AcquireWithin(ctx, lockPath, clock.New(), "af database branch", 5*time.Minute)
	if err != nil {
		return nil, fmt.Errorf("branchowner: lock branch decision: %w", err)
	}
	return func() { _ = l.Release() }, nil
}

// ciOwner is the identity of a hosted CI job: the owner and host hashes, and the
// run the owner belongs to. Family is a hash of the repository, ref and workflow
// (or GitLab project, ref and job name): every job of one family shares one
// environment name, so a family is where two owners can collide. RunID and
// Attempt order the owners of one family, and Job tells the jobs of one run
// apart. Hashes and numbers only, never a name.
type ciOwner struct {
	OwnerHash string
	HostHash  string
	Family    string
	RunID     int64
	Attempt   int
	Job       string
}

// ciIdentity derives the owner and host of a hosted CI job from its environment.
// A hosted runner is a new machine on every run, so the machine id would make a
// branch left by a cancelled run look like another machine's, and it would refuse
// the next run of the same pull request until it expired. The job's own identity
// survives a rerun: the same repository, ref and workflow form the family, and the
// run, attempt and job tell the owners of that family apart. Separate af
// invocations inside one job share an environment, so they share one owner.
//
// A run id that cannot be read is 0, which the policy never orders, and so is a run
// whose job or runner name is empty, since such jobs cannot be told apart: an owner
// whose run cannot be read is refused rather than taken over. The hashes carry no
// repository, ref or job text. ok is false outside a complete CI environment.
func ciIdentity(getenv func(string) string) (ciOwner, bool) {
	if getenv("GITHUB_ACTIONS") == "true" && getenv("GITHUB_REPOSITORY") != "" && getenv("GITHUB_REF") != "" {
		repo, ref, workflow := getenv("GITHUB_REPOSITORY"), getenv("GITHUB_REF"), getenv("GITHUB_WORKFLOW")
		family := digest12("ci|" + repo + "|" + ref + "|" + workflow)
		runID, err := strconv.ParseInt(getenv("GITHUB_RUN_ID"), 10, 64)
		if err != nil || getenv("GITHUB_JOB") == "" || getenv("RUNNER_NAME") == "" {
			// Without a job or runner name the job cannot be told from its matrix
			// siblings, so its run is not ordered either.
			runID = 0
		}
		attempt, err := strconv.Atoi(getenv("GITHUB_RUN_ATTEMPT"))
		if err != nil {
			attempt = 0
		}
		job := digest12("job|" + getenv("GITHUB_JOB") + "|" + getenv("RUNNER_NAME"))
		owner := digest12(family + "|" + strconv.FormatInt(runID, 10) + "|" + strconv.Itoa(attempt) + "|" + job)
		return ciOwner{
			OwnerHash: owner, HostHash: digest12("cihost|" + family), Family: family,
			RunID: runID, Attempt: attempt, Job: job,
		}, true
	}
	if getenv("GITLAB_CI") == "true" && getenv("CI_PROJECT_PATH") != "" && getenv("CI_COMMIT_REF_NAME") != "" {
		project, ref, job := getenv("CI_PROJECT_PATH"), getenv("CI_COMMIT_REF_NAME"), getenv("CI_JOB_NAME")
		family := digest12("ci|" + project + "|" + ref + "|" + job)
		// A retried GitLab job gets a new, higher job id, which orders it after the
		// attempt it retries.
		runID, err := strconv.ParseInt(getenv("CI_JOB_ID"), 10, 64)
		if err != nil {
			runID = 0
		}
		owner := digest12(family + "|" + strconv.FormatInt(runID, 10))
		return ciOwner{
			OwnerHash: owner, HostHash: digest12("cihost|" + family), Family: family, RunID: runID,
		}, true
	}
	return ciOwner{}, false
}
