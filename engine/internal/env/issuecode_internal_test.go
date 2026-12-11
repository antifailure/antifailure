package env

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/events"
	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/state"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// TestPersonaMailNeverCallsMint verifies that PersonaMail never calls the mint path.
// It uses personaMailFrom with a fake capture function to avoid docker.
func TestPersonaMailNeverCallsMint(t *testing.T) {
	c := clock.New()
	bus := events.NewBus(c)
	sink := events.NewMemorySink(64)
	bus.AddSink(sink)

	root := t.TempDir()
	st, err := state.Open(context.Background(), root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	o, err := New(Options{
		Root: root, Manifest: &schema.Manifest{
			Name: "app",
			Personas: []schema.Persona{
				{Name: "customer", Email: "customer@example.test", Login: schema.LoginEmailCode},
			},
		}, Branch: "main",
		Clock: c, Redactor: redact.New(),
		Getenv: func(k string) string {
			if k == MaskingKeyEnv {
				return "a-project-key-long-enough-to-be-accepted"
			}
			return ""
		},
	})
	require.NoError(t, err)

	// Fake capture function that returns empty messages (no docker needed).
	fakeCapture := func(ctx context.Context, limit int) ([]local.Message, error) {
		return []local.Message{}, nil
	}

	// Call personaMailFrom twice - should not call mint path.
	_, err = o.personaMailFrom(context.Background(), 200, fakeCapture)
	require.NoError(t, err)
	_, err = o.personaMailFrom(context.Background(), 200, fakeCapture)
	require.NoError(t, err)

	// The minted file should not exist because PersonaMail never mints.
	mintedFile := filepath.Join(root, StateDir, "minted-"+o.envID+".json")
	_, err = os.Stat(mintedFile)
	require.True(t, os.IsNotExist(err), "minted file should not be created by PersonaMail")

	// Now test that previously minted messages are included and sorted by Seq.
	mintedMsg := local.Message{
		Seq:      5,
		Event:    "message",
		AtRaw:    c.Now().UTC().Format(time.RFC3339Nano),
		Provider: "supabase-auth",
		Kind:     "email",
		From:     "supabase-auth",
		To:       []string{"customer@example.test"},
		Subject:  "Your sign in code",
		Code:     "minted-123",
	}
	o.writeMinted([]local.Message{mintedMsg})

	capturedMsgs := []local.Message{
		{Seq: 1, Event: "message", AtRaw: c.Now().UTC().Format(time.RFC3339Nano), Provider: "test", Kind: "email", From: "test", To: []string{"customer@example.test"}, Subject: "code", Code: "111111"},
		{Seq: 3, Event: "message", AtRaw: c.Now().UTC().Format(time.RFC3339Nano), Provider: "test", Kind: "email", From: "test", To: []string{"customer@example.test"}, Subject: "code", Code: "333333"},
	}
	fakeCaptureWithMessages := func(ctx context.Context, limit int) ([]local.Message, error) {
		return capturedMsgs, nil
	}

	msgs, err := o.personaMailFrom(context.Background(), 200, fakeCaptureWithMessages)
	require.NoError(t, err)
	require.Len(t, msgs, 3, "should have 2 captured + 1 minted")
	// Verify sorted by Seq: 1, 3, 5
	require.Equal(t, uint64(1), msgs[0].Seq)
	require.Equal(t, uint64(3), msgs[1].Seq)
	require.Equal(t, uint64(5), msgs[2].Seq)
	require.Equal(t, "111111", msgs[0].Code)
	require.Equal(t, "333333", msgs[1].Code)
	require.Equal(t, "minted-123", msgs[2].Code)
}

// TestIssueCodeReturnsNewestOfThreeCapturedCodes verifies that issueCode returns
// the newest of three captured codes for the persona (Seq 3), not the oldest.
func TestIssueCodeReturnsNewestOfThreeCapturedCodes(t *testing.T) {
	c := clock.New()
	bus := events.NewBus(c)
	sink := events.NewMemorySink(64)
	bus.AddSink(sink)

	root := t.TempDir()
	st, err := state.Open(context.Background(), root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	o, err := New(Options{
		Root: root, Manifest: &schema.Manifest{
			Name: "app",
			Personas: []schema.Persona{
				{Name: "customer", Email: "customer@example.test", Login: schema.LoginEmailCode},
			},
		}, Branch: "main",
		Clock: c, Redactor: redact.New(),
		Getenv: func(k string) string {
			if k == MaskingKeyEnv {
				return "a-project-key-long-enough-to-be-accepted"
			}
			return ""
		},
	})
	require.NoError(t, err)

	// Manually add three captured messages with increasing Seq.
	// We simulate this by writing to the sidecar's capture, but for this test
	// we'll use the issueDeps fake directly.
	captured := []local.Message{
		{Seq: 1, Event: "message", AtRaw: c.Now().UTC().Format(time.RFC3339Nano), Provider: "test", Kind: "email", From: "test", To: []string{"customer@example.test"}, Subject: "code", Code: "111111"},
		{Seq: 2, Event: "message", AtRaw: c.Now().UTC().Format(time.RFC3339Nano), Provider: "test", Kind: "email", From: "test", To: []string{"customer@example.test"}, Subject: "code", Code: "222222"},
		{Seq: 3, Event: "message", AtRaw: c.Now().UTC().Format(time.RFC3339Nano), Provider: "test", Kind: "email", From: "test", To: []string{"customer@example.test"}, Subject: "code", Code: "333333"},
	}

	mintCalled := false
	d := issueDeps{
		captured: func(ctx context.Context, limit int) ([]local.Message, error) {
			return captured, nil
		},
		mint: func(ctx context.Context, to string) (local.Message, bool, error) {
			mintCalled = true
			return local.Message{}, false, nil
		},
		sleep: func(ctx context.Context, d time.Duration) error {
			return nil
		},
		now: c.Now,
	}

	msg, err := o.issueCode(context.Background(), d, "customer@example.test", 0, true, true, 30*time.Second)
	require.NoError(t, err)
	require.False(t, mintCalled, "mint should not be called when captured messages exist")
	require.Equal(t, uint64(3), msg.Seq, "should return the newest (Seq 3)")
	require.Equal(t, "333333", msg.Code)
}

// TestIssueCodeIgnoresCodeWithSeqLessThanEqualSinceAndMints verifies that
// issueCode ignores a code with Seq <= since and mints one (mint called exactly
// once) when since is 5 and the newest captured is 5.
func TestIssueCodeIgnoresCodeWithSeqLessThanEqualSinceAndMints(t *testing.T) {
	c := clock.New()
	bus := events.NewBus(c)
	sink := events.NewMemorySink(64)
	bus.AddSink(sink)

	root := t.TempDir()
	st, err := state.Open(context.Background(), root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	o, err := New(Options{
		Root: root, Manifest: &schema.Manifest{
			Name: "app",
			Personas: []schema.Persona{
				{Name: "customer", Email: "customer@example.test", Login: schema.LoginEmailCode},
			},
		}, Branch: "main",
		Clock: c, Redactor: redact.New(),
		Getenv: func(k string) string {
			if k == MaskingKeyEnv {
				return "a-project-key-long-enough-to-be-accepted"
			}
			return ""
		},
	})
	require.NoError(t, err)

	// Captured message with Seq 5 (<= since=5).
	captured := []local.Message{
		{Seq: 5, Event: "message", AtRaw: c.Now().UTC().Format(time.RFC3339Nano), Provider: "test", Kind: "email", From: "test", To: []string{"customer@example.test"}, Subject: "code", Code: "555555"},
	}

	mintCallCount := 0
	mintedMsg := local.Message{
		Seq:      6, // Will be overridden by issueCode
		Event:    "message",
		AtRaw:    c.Now().UTC().Format(time.RFC3339Nano),
		Provider: "supabase-auth",
		Kind:     "email",
		From:     "supabase-auth",
		To:       []string{"customer@example.test"},
		Subject:  "Your sign in code (made by Antifailure, not mailed)",
		Code:     "minted-123",
	}

	d := issueDeps{
		captured: func(ctx context.Context, limit int) ([]local.Message, error) {
			return captured, nil
		},
		mint: func(ctx context.Context, to string) (local.Message, bool, error) {
			mintCallCount++
			return mintedMsg, true, nil
		},
		sleep: func(ctx context.Context, d time.Duration) error {
			return nil
		},
		now: c.Now,
	}

	msg, err := o.issueCode(context.Background(), d, "customer@example.test", 5, true, true, 30*time.Second)
	require.NoError(t, err)
	require.Equal(t, 1, mintCallCount, "mint should be called exactly once")
	require.Equal(t, "minted-123", msg.Code)
	require.Equal(t, uint64(6), msg.Seq, "Seq should be highest+1 (5+1=6)")
}

// TestMintedCodeGetsSeqHighestPlusOneAndPersisted verifies that a minted code
// gets Seq = highest + 1 and is persisted: a second issueCode call with since
// below it and mint true returns it without calling mint again.
func TestMintedCodeGetsSeqHighestPlusOneAndPersisted(t *testing.T) {
	c := clock.New()
	bus := events.NewBus(c)
	sink := events.NewMemorySink(64)
	bus.AddSink(sink)

	root := t.TempDir()
	st, err := state.Open(context.Background(), root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	o, err := New(Options{
		Root: root, Manifest: &schema.Manifest{
			Name: "app",
			Personas: []schema.Persona{
				{Name: "customer", Email: "customer@example.test", Login: schema.LoginEmailCode},
			},
		}, Branch: "main",
		Clock: c, Redactor: redact.New(),
		Getenv: func(k string) string {
			if k == MaskingKeyEnv {
				return "a-project-key-long-enough-to-be-accepted"
			}
			return ""
		},
	})
	require.NoError(t, err)

	// First call: no captured messages, mint should be called.
	mintCallCount := 0
	mintedMsg := local.Message{
		Event:    "message",
		AtRaw:    c.Now().UTC().Format(time.RFC3339Nano),
		Provider: "supabase-auth",
		Kind:     "email",
		From:     "supabase-auth",
		To:       []string{"customer@example.test"},
		Subject:  "Your sign in code (made by Antifailure, not mailed)",
		Code:     "persisted-123",
	}

	d := issueDeps{
		captured: func(ctx context.Context, limit int) ([]local.Message, error) {
			return []local.Message{}, nil
		},
		mint: func(ctx context.Context, to string) (local.Message, bool, error) {
			mintCallCount++
			return mintedMsg, true, nil
		},
		sleep: func(ctx context.Context, d time.Duration) error {
			return nil
		},
		now: c.Now,
	}

	// First call - should mint.
	msg1, err := o.issueCode(context.Background(), d, "customer@example.test", 0, true, true, 30*time.Second)
	require.NoError(t, err)
	require.Equal(t, 1, mintCallCount, "mint should be called once on first call")
	require.Equal(t, "persisted-123", msg1.Code)
	require.Equal(t, uint64(1), msg1.Seq, "first minted gets Seq 1 (highest 0 + 1)")

	// Second call - should return persisted message without calling mint again.
	msg2, err := o.issueCode(context.Background(), d, "customer@example.test", 0, true, true, 30*time.Second)
	require.NoError(t, err)
	require.Equal(t, 1, mintCallCount, "mint should NOT be called again on second call")
	require.Equal(t, "persisted-123", msg2.Code)
	require.Equal(t, uint64(1), msg2.Seq, "should return the same persisted message")
}

// TestIssueCodeRateLimitedRetryAfter2sTimeout30s verifies that RateLimited with
// RetryAfter 2s and a timeout of 30s: sleep is called with 2s once, then mint
// succeeds on the second try, mint called twice.
func TestIssueCodeRateLimitedRetryAfter2sTimeout30s(t *testing.T) {
	c := clock.New()
	bus := events.NewBus(c)
	sink := events.NewMemorySink(64)
	bus.AddSink(sink)

	root := t.TempDir()
	st, err := state.Open(context.Background(), root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	o, err := New(Options{
		Root: root, Manifest: &schema.Manifest{
			Name: "app",
			Personas: []schema.Persona{
				{Name: "customer", Email: "customer@example.test", Login: schema.LoginEmailCode},
			},
		}, Branch: "main",
		Clock: c, Redactor: redact.New(),
		Getenv: func(k string) string {
			if k == MaskingKeyEnv {
				return "a-project-key-long-enough-to-be-accepted"
			}
			return ""
		},
	})
	require.NoError(t, err)

	mintCallCount := 0
	sleepDurations := []time.Duration{}
	mintedMsg := local.Message{
		Event:    "message",
		AtRaw:    c.Now().UTC().Format(time.RFC3339Nano),
		Provider: "supabase-auth",
		Kind:     "email",
		From:     "supabase-auth",
		To:       []string{"customer@example.test"},
		Subject:  "Your sign in code (made by Antifailure, not mailed)",
		Code:     "after-retry-123",
	}

	d := issueDeps{
		captured: func(ctx context.Context, limit int) ([]local.Message, error) {
			return []local.Message{}, nil
		},
		mint: func(ctx context.Context, to string) (local.Message, bool, error) {
			mintCallCount++
			if mintCallCount == 1 {
				return local.Message{}, false, &personas.RateLimited{RetryAfter: 2 * time.Second}
			}
			return mintedMsg, true, nil
		},
		sleep: func(ctx context.Context, d time.Duration) error {
			sleepDurations = append(sleepDurations, d)
			return nil
		},
		now: c.Now,
	}

	msg, err := o.issueCode(context.Background(), d, "customer@example.test", 0, true, true, 30*time.Second)
	require.NoError(t, err)
	require.Equal(t, 2, mintCallCount, "mint should be called twice (once failed, once succeeded)")
	require.Equal(t, "after-retry-123", msg.Code)
	require.Equal(t, uint64(1), msg.Seq)
	require.Len(t, sleepDurations, 1, "sleep should be called once for the retry")
	require.Equal(t, 2*time.Second, sleepDurations[0], "sleep should be called with RetryAfter (2s)")
}

// TestIssueCodeRateLimitedRetryAfter120sTimeout30s verifies that RateLimited
// with RetryAfter 120s and timeout 30s: returns an error containing "120 more
// seconds"... use the number remaining as the code computes it, assert it
// contains "run it again after that" and not the persona's address; sleep never
// called with 120s.
func TestIssueCodeRateLimitedRetryAfter120sTimeout30s(t *testing.T) {
	c := clock.New()
	bus := events.NewBus(c)
	sink := events.NewMemorySink(64)
	bus.AddSink(sink)

	root := t.TempDir()
	st, err := state.Open(context.Background(), root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	o, err := New(Options{
		Root: root, Manifest: &schema.Manifest{
			Name: "app",
			Personas: []schema.Persona{
				{Name: "customer", Email: "customer@example.test", Login: schema.LoginEmailCode},
			},
		}, Branch: "main",
		Clock: c, Redactor: redact.New(),
		Getenv: func(k string) string {
			if k == MaskingKeyEnv {
				return "a-project-key-long-enough-to-be-accepted"
			}
			return ""
		},
	})
	require.NoError(t, err)

	sleepDurations := []time.Duration{}
	d := issueDeps{
		captured: func(ctx context.Context, limit int) ([]local.Message, error) {
			return []local.Message{}, nil
		},
		mint: func(ctx context.Context, to string) (local.Message, bool, error) {
			return local.Message{}, false, &personas.RateLimited{RetryAfter: 120 * time.Second}
		},
		sleep: func(ctx context.Context, d time.Duration) error {
			sleepDurations = append(sleepDurations, d)
			return nil
		},
		now: c.Now,
	}

	_, err = o.issueCode(context.Background(), d, "customer@example.test", 0, true, true, 30*time.Second)
	require.Error(t, err)
	errStr := err.Error()
	require.Contains(t, errStr, "120 more seconds", "error should mention remaining seconds")
	require.Contains(t, errStr, "run it again after that", "error should say to run again")
	require.NotContains(t, errStr, "customer@example.test", "error should not contain the persona's address")
	require.Empty(t, sleepDurations, "sleep should NOT be called with 120s when timeout is shorter")
}

// TestIssueCodeMintFalseNothingCapturedReturnsAFNET011 verifies that mint=false
// and nothing captured: returns AFNET011 after the (fake clock) deadline, mint
// never called.
func TestIssueCodeMintFalseNothingCapturedReturnsAFNET011(t *testing.T) {
	c := clock.NewFake(time.Time{})
	bus := events.NewBus(c)
	sink := events.NewMemorySink(64)
	bus.AddSink(sink)

	root := t.TempDir()
	st, err := state.Open(context.Background(), root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	o, err := New(Options{
		Root: root, Manifest: &schema.Manifest{
			Name: "app",
			Personas: []schema.Persona{
				{Name: "customer", Email: "customer@example.test", Login: schema.LoginEmailCode},
			},
		}, Branch: "main",
		Clock: c, Redactor: redact.New(),
		Getenv: func(k string) string {
			if k == MaskingKeyEnv {
				return "a-project-key-long-enough-to-be-accepted"
			}
			return ""
		},
	})
	require.NoError(t, err)

	mintCalled := false
	sleepCalled := false
	d := issueDeps{
		captured: func(ctx context.Context, limit int) ([]local.Message, error) {
			return []local.Message{}, nil
		},
		mint: func(ctx context.Context, to string) (local.Message, bool, error) {
			mintCalled = true
			return local.Message{}, false, nil
		},
		sleep: func(ctx context.Context, d time.Duration) error {
			sleepCalled = true
			// Advance clock by the sleep duration to simulate time passing.
			c.Advance(d)
			return nil
		},
		now: c.Now,
	}

	_, err = o.issueCode(context.Background(), d, "customer@example.test", 0, false, true, 1*time.Second)
	require.Error(t, err)
	var codedErr *aferrors.Error
	require.True(t, aferrors.As(err, &codedErr) && codedErr.Entry.Code == aferrors.AFNET011, "error should be AFNET011")
	require.False(t, mintCalled, "mint should never be called when mint=false")
	require.True(t, sleepCalled, "sleep should be called while waiting")
}

// TestIssueCodeTwoGoroutinesSamePersonaMintOnce verifies that two goroutines
// call issueCode for the same persona at once with since 0 and a mint that
// sleeps 100ms: mint called exactly once and both get the same code.
func TestIssueCodeTwoGoroutinesSamePersonaMintOnce(t *testing.T) {
	c := clock.New()
	bus := events.NewBus(c)
	sink := events.NewMemorySink(64)
	bus.AddSink(sink)

	root := t.TempDir()
	st, err := state.Open(context.Background(), root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	o, err := New(Options{
		Root: root, Manifest: &schema.Manifest{
			Name: "app",
			Personas: []schema.Persona{
				{Name: "customer", Email: "customer@example.test", Login: schema.LoginEmailCode},
			},
		}, Branch: "main",
		Clock: c, Redactor: redact.New(),
		Getenv: func(k string) string {
			if k == MaskingKeyEnv {
				return "a-project-key-long-enough-to-be-accepted"
			}
			return ""
		},
	})
	require.NoError(t, err)

	var mintMu sync.Mutex
	mintCallCount := 0
	mintedMsg := local.Message{
		Event:    "message",
		AtRaw:    c.Now().UTC().Format(time.RFC3339Nano),
		Provider: "supabase-auth",
		Kind:     "email",
		From:     "supabase-auth",
		To:       []string{"customer@example.test"},
		Subject:  "Your sign in code (made by Antifailure, not mailed)",
		Code:     "shared-123",
	}

	d := issueDeps{
		captured: func(ctx context.Context, limit int) ([]local.Message, error) {
			return []local.Message{}, nil
		},
		mint: func(ctx context.Context, to string) (local.Message, bool, error) {
			mintMu.Lock()
			mintCallCount++
			mintMu.Unlock()
			// Sleep to simulate slow mint, giving the other goroutine time to
			// try to acquire the lock.
			time.Sleep(100 * time.Millisecond)
			return mintedMsg, true, nil
		},
		sleep: func(ctx context.Context, d time.Duration) error {
			return nil
		},
		now: c.Now,
	}

	var wg sync.WaitGroup
	var msg1, msg2 local.Message
	var err1, err2 error

	wg.Add(2)
	go func() {
		defer wg.Done()
		msg1, err1 = o.issueCode(context.Background(), d, "customer@example.test", 0, true, true, 30*time.Second)
	}()
	go func() {
		defer wg.Done()
		msg2, err2 = o.issueCode(context.Background(), d, "customer@example.test", 0, true, true, 30*time.Second)
	}()
	wg.Wait()

	require.NoError(t, err1)
	require.NoError(t, err2)
	require.Equal(t, 1, mintCallCount, "mint should be called exactly once across both goroutines")
	require.Equal(t, msg1.Code, msg2.Code, "both goroutines should get the same code")
	require.Equal(t, msg1.Seq, msg2.Seq, "both goroutines should get the same Seq")
}

// TestIssueCodeNotEmailedPersonaMintNeverCalled verifies that for a non-emailed
// persona, mint is never called even with mint true.
func TestIssueCodeNotEmailedPersonaMintNeverCalled(t *testing.T) {
	c := clock.New()
	bus := events.NewBus(c)
	sink := events.NewMemorySink(64)
	bus.AddSink(sink)

	root := t.TempDir()
	st, err := state.Open(context.Background(), root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	o, err := New(Options{
		Root: root, Manifest: &schema.Manifest{
			Name: "app",
			Personas: []schema.Persona{
				{Name: "customer", Email: "customer@example.test", Login: schema.LoginPassword}, // NOT email code or magic link
			},
		}, Branch: "main",
		Clock: c, Redactor: redact.New(),
		Getenv: func(k string) string {
			if k == MaskingKeyEnv {
				return "a-project-key-long-enough-to-be-accepted"
			}
			return ""
		},
	})
	require.NoError(t, err)

	mintCalled := false
	d := issueDeps{
		captured: func(ctx context.Context, limit int) ([]local.Message, error) {
			return []local.Message{}, nil
		},
		mint: func(ctx context.Context, to string) (local.Message, bool, error) {
			mintCalled = true
			return local.Message{}, false, nil
		},
		sleep: func(ctx context.Context, d time.Duration) error {
			return nil
		},
		now: c.Now,
	}

	// Wait for a non-persona address - should timeout with AFNET011 without calling mint.
	_, err = o.issueCode(context.Background(), d, "stranger@example.test", 0, true, false, 1*time.Second)
	require.Error(t, err)
	var codedErr *aferrors.Error
	require.True(t, aferrors.As(err, &codedErr) && codedErr.Entry.Code == aferrors.AFNET011)
	require.False(t, mintCalled, "mint should never be called for non-emailed persona")
}

// TestIssueCodeOtherPersonaCodeNeverReturned verifies that a code from another
// persona is never returned.
func TestIssueCodeOtherPersonaCodeNeverReturned(t *testing.T) {
	c := clock.New()
	bus := events.NewBus(c)
	sink := events.NewMemorySink(64)
	bus.AddSink(sink)

	root := t.TempDir()
	st, err := state.Open(context.Background(), root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	o, err := New(Options{
		Root: root, Manifest: &schema.Manifest{
			Name: "app",
			Personas: []schema.Persona{
				{Name: "customer", Email: "customer@example.test", Login: schema.LoginEmailCode},
				{Name: "admin", Email: "admin@example.test", Login: schema.LoginEmailCode},
			},
		}, Branch: "main",
		Clock: c, Redactor: redact.New(),
		Getenv: func(k string) string {
			if k == MaskingKeyEnv {
				return "a-project-key-long-enough-to-be-accepted"
			}
			return ""
		},
	})
	require.NoError(t, err)

	// Captured message for admin@example.test (different persona).
	captured := []local.Message{
		{Seq: 10, Event: "message", AtRaw: c.Now().UTC().Format(time.RFC3339Nano), Provider: "test", Kind: "email", From: "test", To: []string{"admin@example.test"}, Subject: "code", Code: "admin-code"},
	}

	mintCalled := false
	mintedMsg := local.Message{
		Event:    "message",
		AtRaw:    c.Now().UTC().Format(time.RFC3339Nano),
		Provider: "supabase-auth",
		Kind:     "email",
		From:     "supabase-auth",
		To:       []string{"customer@example.test"},
		Subject:  "Your sign in code (made by Antifailure, not mailed)",
		Code:     "customer-minted-123",
	}

	d := issueDeps{
		captured: func(ctx context.Context, limit int) ([]local.Message, error) {
			return captured, nil
		},
		mint: func(ctx context.Context, to string) (local.Message, bool, error) {
			mintCalled = true
			return mintedMsg, true, nil
		},
		sleep: func(ctx context.Context, d time.Duration) error {
			return nil
		},
		now: c.Now,
	}

	// Wait for customer@example.test - should NOT return admin's code, should mint instead.
	msg, err := o.issueCode(context.Background(), d, "customer@example.test", 0, true, true, 30*time.Second)
	require.NoError(t, err)
	require.True(t, mintCalled, "mint should be called because captured code is for different persona")
	require.Equal(t, "customer-minted-123", msg.Code)
	require.Equal(t, "customer@example.test", msg.Recipient())
}

// TestIssueCodePlainMessageNoCodeNoLinkEmptyToSubjectWelcome verifies that
// a wait for a plain captured message with no code and no link, to empty and
// subject "Welcome", returns it.
func TestIssueCodePlainMessageNoCodeNoLinkEmptyToSubjectWelcome(t *testing.T) {
	c := clock.New()
	bus := events.NewBus(c)
	sink := events.NewMemorySink(64)
	bus.AddSink(sink)

	root := t.TempDir()
	st, err := state.Open(context.Background(), root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	o, err := New(Options{
		Root: root, Manifest: &schema.Manifest{
			Name: "app",
			Personas: []schema.Persona{
				{Name: "customer", Email: "customer@example.test", Login: schema.LoginEmailCode},
			},
		}, Branch: "main",
		Clock: c, Redactor: redact.New(),
		Getenv: func(k string) string {
			if k == MaskingKeyEnv {
				return "a-project-key-long-enough-to-be-accepted"
			}
			return ""
		},
	})
	require.NoError(t, err)

	// Plain message with no code, no link, empty to (will match since to=""),
	// subject "Welcome".
	captured := []local.Message{
		{Seq: 1, Event: "message", AtRaw: c.Now().UTC().Format(time.RFC3339Nano), Provider: "test", Kind: "email", From: "noreply@example.test", To: []string{}, Subject: "Welcome to our service", Text: "Hello"},
	}

	mintCalled := false
	d := issueDeps{
		captured: func(ctx context.Context, limit int) ([]local.Message, error) {
			return captured, nil
		},
		mint: func(ctx context.Context, to string) (local.Message, bool, error) {
			mintCalled = true
			return local.Message{}, false, nil
		},
		sleep: func(ctx context.Context, d time.Duration) error {
			return nil
		},
		now: c.Now,
	}

	// Wait with empty to and subject "Welcome" - should return the plain message.
	msg, err := o.issueCode(context.Background(), d, "", 0, false, false, 30*time.Second)
	require.NoError(t, err)
	require.False(t, mintCalled, "mint should not be called for plain message")
	require.Equal(t, uint64(1), msg.Seq)
	require.Equal(t, "Welcome to our service", msg.Subject)
	require.Empty(t, msg.Code)
	require.Empty(t, msg.Link())
}

// TestIssueCodeNewestOfTwoPlainMessagesSameRecipient verifies that the newest
// of two plain messages for the same recipient is returned.
func TestIssueCodeNewestOfTwoPlainMessagesSameRecipient(t *testing.T) {
	c := clock.New()
	bus := events.NewBus(c)
	sink := events.NewMemorySink(64)
	bus.AddSink(sink)

	root := t.TempDir()
	st, err := state.Open(context.Background(), root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	o, err := New(Options{
		Root: root, Manifest: &schema.Manifest{
			Name: "app",
			Personas: []schema.Persona{
				{Name: "customer", Email: "customer@example.test", Login: schema.LoginEmailCode},
			},
		}, Branch: "main",
		Clock: c, Redactor: redact.New(),
		Getenv: func(k string) string {
			if k == MaskingKeyEnv {
				return "a-project-key-long-enough-to-be-accepted"
			}
			return ""
		},
	})
	require.NoError(t, err)

	// Two plain messages for the same recipient, no code, no link.
	captured := []local.Message{
		{Seq: 1, Event: "message", AtRaw: c.Now().UTC().Format(time.RFC3339Nano), Provider: "test", Kind: "email", From: "noreply@example.test", To: []string{"customer@example.test"}, Subject: "First message", Text: "First"},
		{Seq: 2, Event: "message", AtRaw: c.Now().UTC().Format(time.RFC3339Nano), Provider: "test", Kind: "email", From: "noreply@example.test", To: []string{"customer@example.test"}, Subject: "Second message", Text: "Second"},
	}

	mintCalled := false
	d := issueDeps{
		captured: func(ctx context.Context, limit int) ([]local.Message, error) {
			return captured, nil
		},
		mint: func(ctx context.Context, to string) (local.Message, bool, error) {
			mintCalled = true
			return local.Message{}, false, nil
		},
		sleep: func(ctx context.Context, d time.Duration) error {
			return nil
		},
		now: c.Now,
	}

	// Wait for customer@example.test with needSecret=false (mint=false) - should return the newest (Seq 2).
	msg, err := o.issueCode(context.Background(), d, "customer@example.test", 0, false, false, 30*time.Second)
	require.NoError(t, err)
	require.False(t, mintCalled, "mint should not be called for plain message")
	require.Equal(t, uint64(2), msg.Seq, "should return the newest message (Seq 2)")
	require.Equal(t, "Second message", msg.Subject)
}

// TestIssueCodeEmailedPersonaWaitDoesNotReturnPlainMessage verifies that a
// persona (emailed) wait does NOT return a plain message with no code and no link.
func TestIssueCodeEmailedPersonaWaitDoesNotReturnPlainMessage(t *testing.T) {
	c := clock.New()
	bus := events.NewBus(c)
	sink := events.NewMemorySink(64)
	bus.AddSink(sink)

	root := t.TempDir()
	st, err := state.Open(context.Background(), root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	o, err := New(Options{
		Root: root, Manifest: &schema.Manifest{
			Name: "app",
			Personas: []schema.Persona{
				{Name: "customer", Email: "customer@example.test", Login: schema.LoginEmailCode},
			},
		}, Branch: "main",
		Clock: c, Redactor: redact.New(),
		Getenv: func(k string) string {
			if k == MaskingKeyEnv {
				return "a-project-key-long-enough-to-be-accepted"
			}
			return ""
		},
	})
	require.NoError(t, err)

	// Plain message with no code, no link, for the persona's address.
	captured := []local.Message{
		{Seq: 1, Event: "message", AtRaw: c.Now().UTC().Format(time.RFC3339Nano), Provider: "test", Kind: "email", From: "noreply@example.test", To: []string{"customer@example.test"}, Subject: "Welcome", Text: "Hello"},
	}

	mintCallCount := 0
	mintedMsg := local.Message{
		Event:    "message",
		AtRaw:    c.Now().UTC().Format(time.RFC3339Nano),
		Provider: "supabase-auth",
		Kind:     "email",
		From:     "supabase-auth",
		To:       []string{"customer@example.test"},
		Subject:  "Your sign in code (made by Antifailure, not mailed)",
		Code:     "minted-123",
	}

	d := issueDeps{
		captured: func(ctx context.Context, limit int) ([]local.Message, error) {
			return captured, nil
		},
		mint: func(ctx context.Context, to string) (local.Message, bool, error) {
			mintCallCount++
			return mintedMsg, true, nil
		},
		sleep: func(ctx context.Context, d time.Duration) error {
			return nil
		},
		now: c.Now,
	}

	// Wait for customer@example.test (emailed persona) - should NOT return the plain message, should mint instead.
	msg, err := o.issueCode(context.Background(), d, "customer@example.test", 0, true, true, 30*time.Second)
	require.NoError(t, err)
	require.Equal(t, 1, mintCallCount, "mint should be called because plain message has no code/link")
	require.Equal(t, "minted-123", msg.Code)
	require.Equal(t, "customer@example.test", msg.Recipient())
}

// TestPersonaMailFromSortsCaptureAndMintedBySeq verifies that personaMailFrom
// returns the capture and the minted messages merged and sorted by Seq ascending.
// The fake capture returns Seq 5 then Seq 2 (out of order) and the minted file
// holds Seq 4 and Seq 1; assert the result order is 1,2,4,5.
func TestPersonaMailFromSortsCaptureAndMintedBySeq(t *testing.T) {
	c := clock.New()
	bus := events.NewBus(c)
	sink := events.NewMemorySink(64)
	bus.AddSink(sink)

	root := t.TempDir()
	st, err := state.Open(context.Background(), root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	o, err := New(Options{
		Root: root, Manifest: &schema.Manifest{
			Name: "app",
			Personas: []schema.Persona{
				{Name: "customer", Email: "customer@example.test", Login: schema.LoginEmailCode},
			},
		}, Branch: "main",
		Clock: c, Redactor: redact.New(),
		Getenv: func(k string) string {
			if k == MaskingKeyEnv {
				return "a-project-key-long-enough-to-be-accepted"
			}
			return ""
		},
	})
	require.NoError(t, err)

	// Write minted messages with Seq 4 and Seq 1 (out of order).
	mintedMsgs := []local.Message{
		{Seq: 4, Event: "message", AtRaw: c.Now().UTC().Format(time.RFC3339Nano), Provider: "supabase-auth", Kind: "email", From: "supabase-auth", To: []string{"customer@example.test"}, Subject: "code", Code: "minted-4"},
		{Seq: 1, Event: "message", AtRaw: c.Now().UTC().Format(time.RFC3339Nano), Provider: "supabase-auth", Kind: "email", From: "supabase-auth", To: []string{"customer@example.test"}, Subject: "code", Code: "minted-1"},
	}
	o.writeMinted(mintedMsgs)

	// Fake capture returns Seq 5 then Seq 2 (out of order).
	capturedMsgs := []local.Message{
		{Seq: 5, Event: "message", AtRaw: c.Now().UTC().Format(time.RFC3339Nano), Provider: "test", Kind: "email", From: "test", To: []string{"customer@example.test"}, Subject: "code", Code: "captured-5"},
		{Seq: 2, Event: "message", AtRaw: c.Now().UTC().Format(time.RFC3339Nano), Provider: "test", Kind: "email", From: "test", To: []string{"customer@example.test"}, Subject: "code", Code: "captured-2"},
	}
	fakeCapture := func(ctx context.Context, limit int) ([]local.Message, error) {
		return capturedMsgs, nil
	}

	msgs, err := o.personaMailFrom(context.Background(), 200, fakeCapture)
	require.NoError(t, err)
	require.Len(t, msgs, 4, "should have 2 captured + 2 minted")

	// Verify sorted by Seq: 1, 2, 4, 5
	require.Equal(t, uint64(1), msgs[0].Seq, "first should be minted Seq 1")
	require.Equal(t, uint64(2), msgs[1].Seq, "second should be captured Seq 2")
	require.Equal(t, uint64(4), msgs[2].Seq, "third should be minted Seq 4")
	require.Equal(t, uint64(5), msgs[3].Seq, "fourth should be captured Seq 5")
	require.Equal(t, "minted-1", msgs[0].Code)
	require.Equal(t, "captured-2", msgs[1].Code)
	require.Equal(t, "minted-4", msgs[2].Code)
	require.Equal(t, "captured-5", msgs[3].Code)
}

// TestAcquireMintLockRemovesAStaleLock verifies that a stale lock (older than
// 2 minutes) is removed and a new lock is acquired. Create the lock file at
// o.mintedFile()+".lock", set its modification time three minutes before the
// fake clock's now with os.Chtimes, then call o.acquireMintLock with a deadline
// ten seconds ahead and assert it returns a release function (no error, quickly)
// and the lock file exists again until release() is called and is gone after.
func TestAcquireMintLockRemovesAStaleLock(t *testing.T) {
	c := clock.NewFake(time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC))
	bus := events.NewBus(c)
	sink := events.NewMemorySink(64)
	bus.AddSink(sink)

	root := t.TempDir()
	st, err := state.Open(context.Background(), root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	o, err := New(Options{
		Root: root, Manifest: &schema.Manifest{
			Name: "app",
			Personas: []schema.Persona{
				{Name: "customer", Email: "customer@example.test", Login: schema.LoginEmailCode},
			},
		}, Branch: "main",
		Clock: c, Redactor: redact.New(),
		Getenv: func(k string) string {
			if k == MaskingKeyEnv {
				return "a-project-key-long-enough-to-be-accepted"
			}
			return ""
		},
	})
	require.NoError(t, err)

	lockPath := o.mintedFile() + ".lock"
	// Ensure state directory exists.
	require.NoError(t, os.MkdirAll(filepath.Dir(lockPath), 0o700))

	// Create lock file with modification time 3 minutes before fake clock's now.
	// Fake clock starts at 2024-01-01 12:00:00 UTC.
	// We need the lock file's mod time to be 11:57:00 UTC (3 minutes before).
	staleTime := time.Date(2024, 1, 1, 11, 57, 0, 0, time.UTC)
	require.NoError(t, os.WriteFile(lockPath, []byte("lock"), 0o600))
	require.NoError(t, os.Chtimes(lockPath, staleTime, staleTime))

	// Verify the lock file exists and is stale.
	fi, err := os.Stat(lockPath)
	require.NoError(t, err)
	require.True(t, c.Now().Sub(fi.ModTime()) > 2*time.Minute, "lock should be stale (>2min)")

	// Build issueDeps with the fake clock's now and a no-op sleep.
	d := issueDeps{
		captured: func(ctx context.Context, limit int) ([]local.Message, error) {
			return []local.Message{}, nil
		},
		mint: func(ctx context.Context, to string) (local.Message, bool, error) {
			return local.Message{}, false, nil
		},
		sleep: func(ctx context.Context, d time.Duration) error {
			return nil
		},
		now: c.Now,
	}

	// Deadline 10 seconds ahead.
	deadline := c.Now().Add(10 * time.Second)

	release, err := o.acquireMintLock(context.Background(), d, deadline)
	require.NoError(t, err, "acquireMintLock should succeed quickly for stale lock")
	require.NotNil(t, release, "release function should be returned")

	// Lock file should exist again (newly created by acquireMintLock).
	fi, err = os.Stat(lockPath)
	require.NoError(t, err)
	require.True(t, fi.ModTime().Equal(c.Now()) || fi.ModTime().After(staleTime), "lock file should be recreated with current time")

	// Call release - lock file should be gone.
	release()
	_, err = os.Stat(lockPath)
	require.True(t, os.IsNotExist(err), "lock file should be removed after release()")
}

// TestAcquireMintLockWaitsForAFreshLock verifies that a fresh lock (mod time
// now) makes acquireMintLock block until the deadline and return an AF-NET-011
// coded error. Use a fake sleep that advances the fake clock so the test does
// not wait in real time.
func TestAcquireMintLockWaitsForAFreshLock(t *testing.T) {
	c := clock.NewFake(time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC))
	bus := events.NewBus(c)
	sink := events.NewMemorySink(64)
	bus.AddSink(sink)

	root := t.TempDir()
	st, err := state.Open(context.Background(), root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	o, err := New(Options{
		Root: root, Manifest: &schema.Manifest{
			Name: "app",
			Personas: []schema.Persona{
				{Name: "customer", Email: "customer@example.test", Login: schema.LoginEmailCode},
			},
		}, Branch: "main",
		Clock: c, Redactor: redact.New(),
		Getenv: func(k string) string {
			if k == MaskingKeyEnv {
				return "a-project-key-long-enough-to-be-accepted"
			}
			return ""
		},
	})
	require.NoError(t, err)

	lockPath := o.mintedFile() + ".lock"
	// Ensure state directory exists.
	require.NoError(t, os.MkdirAll(filepath.Dir(lockPath), 0o700))

	// Create a fresh lock file (mod time = now).
	require.NoError(t, os.WriteFile(lockPath, []byte("lock"), 0o600))

	// Verify the lock file exists and is fresh.
	fi, err := os.Stat(lockPath)
	require.NoError(t, err)
	require.True(t, c.Now().Sub(fi.ModTime()) < 2*time.Minute, "lock should be fresh (<2min)")

	// Build issueDeps with a sleep that advances the fake clock.
	sleepCalls := 0
	d := issueDeps{
		captured: func(ctx context.Context, limit int) ([]local.Message, error) {
			return []local.Message{}, nil
		},
		mint: func(ctx context.Context, to string) (local.Message, bool, error) {
			return local.Message{}, false, nil
		},
		sleep: func(ctx context.Context, dur time.Duration) error {
			sleepCalls++
			// Advance the fake clock by the sleep duration.
			c.Advance(dur)
			return nil
		},
		now: c.Now,
	}

	// Deadline 1 second ahead.
	deadline := c.Now().Add(1 * time.Second)

	release, err := o.acquireMintLock(context.Background(), d, deadline)
	require.Error(t, err, "acquireMintLock should fail with deadline exceeded")
	require.Nil(t, release, "release should be nil on error")

	var codedErr *aferrors.Error
	require.True(t, aferrors.As(err, &codedErr) && codedErr.Entry.Code == aferrors.AFNET011, "error should be AFNET011")
	require.True(t, sleepCalls > 0, "sleep should have been called at least once")

	// Lock file should still exist (held by the other process).
	_, err = os.Stat(lockPath)
	require.NoError(t, err, "lock file should still exist after failed acquire")
}

// TestIssueCodeMessageWithMultipleToAddresses verifies that a message with
// To {"other@x", "customer@example.test"} is found for customer@example.test.
func TestIssueCodeMessageWithMultipleToAddresses(t *testing.T) {
	c := clock.New()
	bus := events.NewBus(c)
	sink := events.NewMemorySink(64)
	bus.AddSink(sink)

	root := t.TempDir()
	st, err := state.Open(context.Background(), root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	o, err := New(Options{
		Root: root, Manifest: &schema.Manifest{
			Name: "app",
			Personas: []schema.Persona{
				{Name: "customer", Email: "customer@example.test", Login: schema.LoginEmailCode},
			},
		}, Branch: "main",
		Clock: c, Redactor: redact.New(),
		Getenv: func(k string) string {
			if k == MaskingKeyEnv {
				return "a-project-key-long-enough-to-be-accepted"
			}
			return ""
		},
	})
	require.NoError(t, err)

	// Message with multiple To addresses, including customer@example.test.
	captured := []local.Message{
		{Seq: 1, Event: "message", AtRaw: c.Now().UTC().Format(time.RFC3339Nano), Provider: "test", Kind: "email", From: "noreply@example.test", To: []string{"other@x", "customer@example.test"}, Subject: "Code", Code: "123456"},
	}

	mintCalled := false
	d := issueDeps{
		captured: func(ctx context.Context, limit int) ([]local.Message, error) {
			return captured, nil
		},
		mint: func(ctx context.Context, to string) (local.Message, bool, error) {
			mintCalled = true
			return local.Message{}, false, nil
		},
		sleep: func(ctx context.Context, d time.Duration) error {
			return nil
		},
		now: c.Now,
	}

	// Wait for customer@example.test - should find the message even though it's not the first To address.
	msg, err := o.issueCode(context.Background(), d, "customer@example.test", 0, false, false, 30*time.Second)
	require.NoError(t, err)
	require.False(t, mintCalled, "mint should not be called when captured message matches")
	require.Equal(t, uint64(1), msg.Seq)
	require.Equal(t, "123456", msg.Code)
	require.Equal(t, "other@x", msg.Recipient(), "Recipient() returns the first To address")
}
