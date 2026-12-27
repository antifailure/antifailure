package env

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/internal/state"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// authAdminer is a database provider that can say where a branch's auth admin
// API is and give the key that opens it. Only a hosted Supabase branch can.
type authAdminer interface {
	AuthAdmin(ctx context.Context, b provider.Branch) (string, secrets.Value, error)
}

// emailedPersona is the manifest persona signing in by a mailed code or link
// with this address, if there is one.
func (o *Orchestrator) emailedPersona(to string) (schema.Persona, bool) {
	for _, p := range o.opts.Manifest.Personas {
		if (p.Login == schema.LoginEmailCode || p.Login == schema.LoginMagicLink || p.Login == schema.LoginSession) &&
			p.Email != "" && strings.EqualFold(p.Email, to) {
			return p, true
		}
	}
	return schema.Persona{}, false
}

// mintFor makes the message a persona's sign in mail would have carried,
// without any mail being sent, for a session the caller holds.
func (o *Orchestrator) mintFor(ctx context.Context, s *session, to, redirectTo string) (local.Message, bool, error) {
	if _, ok := o.emailedPersona(to); !ok {
		return local.Message{}, false, nil
	}
	admin, ok := s.dbProv.(authAdminer)
	if !ok {
		return local.Message{}, false, nil
	}
	b := o.environmentBranch(ctx, s)
	if b.ProviderRef == "" {
		return local.Message{}, false, nil
	}
	base, key, err := admin.AuthAdmin(ctx, b)
	if err != nil {
		return local.Message{}, false, err
	}
	o.opts.Redactor.Register(key.Reveal())
	minted, err := personas.MintSignIn(ctx, nil, base, key, to, redirectTo)
	if err != nil {
		return local.Message{}, false, err
	}
	now := o.opts.Clock.Now()
	msg := local.Message{
		Event:    "message",
		AtRaw:    now.UTC().Format(time.RFC3339Nano),
		Provider: "supabase-auth",
		Kind:     "email",
		From:     "supabase-auth",
		To:       []string{to},
		Subject:  "Your sign in code (made by Antifailure, not mailed)",
		Code:     minted.Code,
	}
	if minted.Link != "" {
		msg.Links = []string{minted.Link}
	}
	return msg, true, nil
}

// mintedFile holds the codes the engine made for this environment, so a second
// `af inbox` process shows the same one the first did.
func (o *Orchestrator) mintedFile() string {
	return filepath.Join(o.opts.Root, StateDir, "minted-"+o.envID+".json")
}

// ownsMintedFile says whether the file is af's own, and not the repository's.
func (o *Orchestrator) ownsMintedFile() bool {
	file := o.mintedFile()
	return state.CheckOwn(context.Background(), filepath.Dir(file), filepath.Base(file)) == nil
}

func (o *Orchestrator) readMinted() []local.Message {
	if !o.ownsMintedFile() {
		return nil
	}
	body, err := os.ReadFile(o.mintedFile())
	if err != nil {
		return nil
	}
	var out []local.Message
	if json.Unmarshal(body, &out) != nil {
		return nil
	}
	return out
}

func (o *Orchestrator) writeMinted(msgs []local.Message) {
	if !o.ownsMintedFile() {
		return
	}
	body, err := json.Marshal(msgs)
	if err != nil {
		return
	}
	// Ensure the state directory exists.
	if err := os.MkdirAll(filepath.Dir(o.mintedFile()), 0o700); err != nil {
		return
	}
	// Owner only: it holds sign in codes for the environment's personas.
	_ = os.WriteFile(o.mintedFile(), body, 0o600)
}

// PersonaMail returns the capture plus the codes the engine already minted
// (read from the state file), sorted by Seq. It NEVER mints. A read that
// mints a code for every emailed persona makes GoTrue's 60 second per address
// cooldown refuse the application's own "send me a code" request (defect P7-2).
func (o *Orchestrator) PersonaMail(ctx context.Context, limit int) ([]local.Message, error) {
	return o.personaMailFrom(ctx, limit, o.Messages)
}

// personaMailFrom is the core implementation of PersonaMail, taking a captured
// function so tests can provide a fake capture without docker.
func (o *Orchestrator) personaMailFrom(ctx context.Context, limit int, captured func(context.Context, int) ([]local.Message, error)) ([]local.Message, error) {
	msgs, err := captured(ctx, limit)
	if err != nil {
		return nil, err
	}
	minted := o.readMinted()
	all := append(append([]local.Message{}, msgs...), minted...)
	sort.SliceStable(all, func(i, j int) bool { return all[i].Seq < all[j].Seq })
	return all, nil
}

// environmentURL returns the environment's own address from o.Status(ctx).
// Empty URL or error: return a plain error.
func (o *Orchestrator) environmentURL(ctx context.Context) (string, error) {
	res, err := o.Status(ctx)
	if err != nil {
		return "", fmt.Errorf("getting environment status: %w", err)
	}
	if res.URL == "" {
		return "", fmt.Errorf("the environment is not running, so there is no address of its own to send the sign in link to")
	}
	return res.URL, nil
}

// issueDeps holds the dependencies for issueCode, allowing tests to fake them.
type issueDeps struct {
	captured func(ctx context.Context, limit int) ([]local.Message, error)
	mint     func(ctx context.Context, to string) (local.Message, bool, error)
	sleep    func(ctx context.Context, d time.Duration) error
	now      func() time.Time
}

// issueDepsFor returns the issueDeps used by WaitForMessageSince and
// PersonaSession, so tests can share the same wiring.
func (o *Orchestrator) issueDepsFor(ctx context.Context) issueDeps {
	return issueDeps{
		captured: func(ctx context.Context, limit int) ([]local.Message, error) {
			msgs, err := o.Messages(ctx, limit)
			if err != nil {
				return nil, err
			}
			return msgs, nil
		},
		mint: func(ctx context.Context, to string) (local.Message, bool, error) {
			redirect, err := o.environmentURL(ctx)
			if err != nil {
				return local.Message{}, false, err
			}
			s, err := o.openReading(ctx)
			if err != nil {
				return local.Message{}, false, err
			}
			defer s.close()
			return o.mintFor(ctx, s, to, redirect)
		},
		sleep: func(ctx context.Context, d time.Duration) error {
			timer := o.opts.Clock.After(d)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer:
				return nil
			}
		},
		now: o.opts.Clock.Now,
	}
}

// newestFor returns the newest message (greatest Seq) from the given slices
// that matches the recipient (case-insensitive), has Seq > since, and carries
// a Code or Link if needSecret is true. When needSecret is false, any message
// qualifies regardless of Code or Link. The recipient test applies only when
// to is non-empty, and matches ANY address in m.To (case-insensitive).
func newestFor(msgs ...[]local.Message) func(to string, since uint64, needSecret bool) *local.Message {
	return func(to string, since uint64, needSecret bool) *local.Message {
		var best *local.Message
		for _, slice := range msgs {
			for i := range slice {
				m := &slice[i]
				if m.Seq <= since {
					continue
				}
				if needSecret && m.Code == "" && m.Link() == "" {
					continue
				}
				if to != "" {
					match := false
					for _, addr := range m.To {
						if strings.EqualFold(addr, to) {
							match = true
							break
						}
					}
					if !match {
						continue
					}
				}
				if best == nil || m.Seq > best.Seq {
					best = m
				}
			}
		}
		return best
	}
}

// acquireMintLock attempts to acquire the mint file lock, returning a release
// function to call on every exit path. It retries every 50ms until the deadline,
// treating lock files older than 2 minutes as stale and removing them. Returns
// AF-NET-011 if the deadline passes before acquiring the lock.
func (o *Orchestrator) acquireMintLock(ctx context.Context, d issueDeps, deadline time.Time) (release func(), err error) {
	lockPath := o.mintedFile() + ".lock"
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return nil, fmt.Errorf("creating mint lock directory: %w", err)
	}

	denied := 0
	for {
		if !d.now().Before(deadline) {
			return nil, aferrors.Coded(aferrors.AFNET011,
				"match", "the filter", "timeout", deadline.Sub(d.now()).Round(time.Second).String())
		}
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			_ = f.Close()
			// Lock acquired; return a release function.
			return func() { _ = os.Remove(lockPath) }, nil
		}
		if releasingOnWindows(err) && denied < maxReleasingRetries {
			// The holder has just released it. Windows keeps a removed file
			// in a delete pending state until its last handle closes, and
			// creating it again meanwhile is refused as access denied rather
			// than as existing, which failed a waiter that only had to try
			// again. Bounded, so a lock genuinely refused to this process
			// still says so instead of waiting out the deadline.
			denied++
			if err := d.sleep(ctx, 50*time.Millisecond); err != nil {
				return nil, err
			}
			continue
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("creating mint lock: %w", err)
		}
		// Check if lock is stale (older than 2 minutes).
		if fi, statErr := os.Stat(lockPath); statErr == nil {
			if d.now().Sub(fi.ModTime()) > 2*time.Minute {
				_ = os.Remove(lockPath)
				continue
			}
		}
		if err := d.sleep(ctx, 50*time.Millisecond); err != nil {
			return nil, err
		}
	}
}

// maxReleasingRetries bounds how often a lock refused as access denied on
// Windows is tried again: forty tries at 50ms is two seconds, far longer than a
// delete pending file outlives its last handle.
const maxReleasingRetries = 40

// releasingOnWindows reports whether err is how Windows refuses to create a
// file another holder is in the middle of removing.
func releasingOnWindows(err error) bool {
	return runtime.GOOS == "windows" && errors.Is(err, os.ErrPermission)
}

// issueCode returns the newest matching message for `to` with Seq > since.
// A code is minted ONLY on demand, once per request, when a waiter asks for a
// persona's code and no captured code newer than its marker exists.
//
// Algorithm:
//   - deadline := now + timeout
//   - Loop: read messages with d.captured merged with o.readMinted(). Choose the
//     message with the greatest Seq such that Seq > since, the recipient matches
//     `to` (if non-empty, case insensitively against any address in m.To), and
//     it carries a Code or a Link when needSecret is true. If found return it.
//   - Else, if mint and needSecret is true: acquire the mint lock
//     (released on EVERY path out of the locked section). After getting the lock
//     RE READ the messages and return a newer matching one if another waiter just
//     minted it. Otherwise call d.mint. On (msg, true, nil): msg.Seq = highest
//     Seq seen anywhere (capture and minted) plus 1, append to the minted list,
//     writeMinted, return msg. On (_, false, nil): remember minting is
//     unavailable and fall through to waiting for the capture only. On an error
//     that errors.As to *personas.RateLimited: if its RetryAfter is longer than
//     the time left before the deadline return a plain error saying how many
//     seconds remain and that the wait was too short; otherwise release the lock,
//     d.sleep(RetryAfter), and try again (loop). Any other mint error: release
//     the lock and return it wrapped.
//   - If minting is not possible or not allowed and nothing matches: if now >=
//     deadline return AFNET011; else d.sleep 250ms (honor ctx.Done) and loop.
func (o *Orchestrator) issueCode(ctx context.Context, d issueDeps, to string, since uint64, mint bool, needSecret bool, timeout time.Duration) (local.Message, error) {
	deadline := d.now().Add(timeout)

	// Track whether minting is unavailable for this persona in this wait.
	mintUnavailable := false

	for {
		// Check deadline first.
		if !d.now().Before(deadline) {
			return local.Message{}, aferrors.Coded(aferrors.AFNET011,
				"match", "the filter", "timeout", timeout.Round(time.Second).String())
		}

		// Read captured messages and minted messages.
		captured, err := d.captured(ctx, 200)
		if err != nil {
			return local.Message{}, err
		}
		minted := o.readMinted()

		// Find the highest Seq across both sources.
		highest := uint64(0)
		for _, m := range captured {
			if m.Seq > highest {
				highest = m.Seq
			}
		}
		for _, m := range minted {
			if m.Seq > highest {
				highest = m.Seq
			}
		}

		// Find the newest matching message with Seq > since using helper.
		if best := newestFor(captured, minted)(to, since, needSecret); best != nil {
			return *best, nil
		}

		// No matching message found. Try to mint if allowed.
		if mint && !mintUnavailable && needSecret {
			// Acquire the mint lock; release on every exit path.
			release, err := o.acquireMintLock(ctx, d, deadline)
			if err != nil {
				return local.Message{}, err
			}

			// RE READ after acquiring the lock: another waiter may have
			// just minted a code for this persona.
			captured, err = d.captured(ctx, 200)
			if err != nil {
				release()
				return local.Message{}, err
			}
			minted = o.readMinted()

			highest = uint64(0)
			for _, m := range captured {
				if m.Seq > highest {
					highest = m.Seq
				}
			}
			for _, m := range minted {
				if m.Seq > highest {
					highest = m.Seq
				}
			}

			// Check again for a newer matching message.
			if best := newestFor(captured, minted)(to, since, needSecret); best != nil {
				release()
				return *best, nil
			}

			// Mint a new code.
			msg, ok, err := d.mint(ctx, to)
			if err != nil {
				var rl *personas.RateLimited
				if errors.As(err, &rl) {
					// Check if RetryAfter is longer than time left.
					timeLeft := deadline.Sub(d.now())
					if rl.RetryAfter > timeLeft {
						release()
						seconds := int(rl.RetryAfter.Seconds())
						return local.Message{}, fmt.Errorf("the branch's auth will not make another sign in code for this persona for %d more seconds, and this wait ends sooner; run it again after that", seconds)
					}
					// Release lock, sleep, and retry.
					release()
					if err := d.sleep(ctx, rl.RetryAfter); err != nil {
						return local.Message{}, err
					}
					continue
				}
				release()
				return local.Message{}, fmt.Errorf("making a sign in code for the persona: %w", err)
			}
			if ok {
				highest++
				msg.Seq = highest
				minted = append(minted, msg)
				o.writeMinted(minted)
				release()
				return msg, nil
			}
			// ok == false means this environment cannot mint.
			release()
			mintUnavailable = true
			// Fall through to waiting for capture.
		}

		// Nothing matched, and either mint is not allowed, not possible,
		// or unavailable. Wait and loop.
		if err := d.sleep(ctx, 250*time.Millisecond); err != nil {
			return local.Message{}, err
		}
	}
}

// WaitForMessageSince blocks until a matching message arrives, with a `since`
// marker and a `mint` flag.
//
// When `to` is an emailed persona and since is nil, since = the highest Seq
// present at the start of the wait ("issued after the wait began").
// When since is non-nil use it.
// For any other `to` (a captured provider's mail) when since is nil use 0 so
// what already arrived still counts, but the NEWEST match is returned.
//
// The subject filter (case insensitive contains) applies to the non-persona
// path only; implement it by wrapping d.captured so non-matching subjects
// are dropped.
func (o *Orchestrator) WaitForMessageSince(ctx context.Context, to, subject string, since *uint64, mint bool, timeout time.Duration) (local.Message, error) {
	// Determine the since marker.
	var sinceVal uint64
	if since != nil {
		sinceVal = *since
	} else {
		// Check if this is an emailed persona.
		if _, emailed := o.emailedPersona(to); emailed {
			// For emailed personas with no since: use highest Seq at start of wait.
			captured, err := o.Messages(ctx, 200)
			if err != nil {
				return local.Message{}, err
			}
			minted := o.readMinted()
			for _, m := range captured {
				if m.Seq > sinceVal {
					sinceVal = m.Seq
				}
			}
			for _, m := range minted {
				if m.Seq > sinceVal {
					sinceVal = m.Seq
				}
			}
		} else {
			// For captured providers: since = 0 so existing messages count.
			sinceVal = 0
		}
	}

	// Build issueDeps from the shared helper, then wrap captured for subject filter.
	d := o.issueDepsFor(ctx)
	if subject != "" {
		if _, emailed := o.emailedPersona(to); !emailed {
			baseCaptured := d.captured
			d.captured = func(ctx context.Context, limit int) ([]local.Message, error) {
				msgs, err := baseCaptured(ctx, limit)
				if err != nil {
					return nil, err
				}
				filtered := msgs[:0]
				lowerSubj := strings.ToLower(subject)
				for _, m := range msgs {
					if strings.Contains(strings.ToLower(m.Subject), lowerSubj) {
						filtered = append(filtered, m)
					}
				}
				return filtered, nil
			}
		}
	}

	// needSecret is true for emailed personas: only messages with Code or Link qualify.
	// For captured provider mail (non-persona), needSecret is false: any message qualifies.
	_, needSecret := o.emailedPersona(to)
	return o.issueCode(ctx, d, to, sinceVal, mint, needSecret, timeout)
}
