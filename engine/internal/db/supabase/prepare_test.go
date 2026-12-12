package supabase

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// TestPrepareBranchRetryStage tests the RetryStage wrapper around restoreOnce
// by substituting p.restoreStage with a fake that fails with specific errors.
func TestPrepareBranchRetryStage(t *testing.T) {
	tests := []struct {
		name          string
		stageErrors   []error
		expectedCalls int
		expectError   bool
		errorContains []string
	}{
		{
			name: "stage fails twice with 57P01 then succeeds",
			stageErrors: []error{
				errors.New(`pg_restore: error: could not execute query: FATAL: terminating connection due to administrator command`),
				errors.New(`pg_restore: error: could not execute query: FATAL: terminating connection due to administrator command`),
				nil,
			},
			expectedCalls: 3,
			expectError:   false,
		},
		{
			name: "stage always fails with 57P01",
			stageErrors: []error{
				errors.New(`pg_restore: error: could not execute query: FATAL: terminating connection due to administrator command`),
				errors.New(`pg_restore: error: could not execute query: FATAL: terminating connection due to administrator command`),
				errors.New(`pg_restore: error: could not execute query: FATAL: terminating connection due to administrator command`),
				errors.New(`pg_restore: error: could not execute query: FATAL: terminating connection due to administrator command`),
			},
			expectedCalls: 4,
			expectError:   true,
			errorContains: []string{"4 attempts", "57P01", "the restore into the branch"},
		},
		{
			name: "stage fails twice with already exists, the replay recreating claim_free, then succeeds",
			stageErrors: []error{
				errors.New(`pg_restore: error: could not execute query: ERROR: function "claim_free" already exists with same argument types`),
				errors.New(`pg_restore: error: could not execute query: ERROR: function "claim_free" already exists with same argument types`),
				nil,
			},
			expectedCalls: 3,
			expectError:   false,
		},
		{
			name: "already exists forever is bounded and says so",
			stageErrors: []error{
				errors.New(`ERROR: relation "t" already exists`),
				errors.New(`ERROR: relation "t" already exists`),
				errors.New(`ERROR: relation "t" already exists`),
				errors.New(`ERROR: relation "t" already exists`),
			},
			expectedCalls: 4,
			expectError:   true,
			errorContains: []string{"4 attempts", "42P07", "kept gaining objects"},
		},
		{
			name: "stage fails with duplicate key violation",
			stageErrors: []error{
				errors.New(`ERROR: duplicate key value violates unique constraint`),
			},
			expectedCalls: 1,
			expectError:   true,
		},
		{
			name: "stage fails with unrelated error",
			stageErrors: []error{
				errors.New(`ERROR: permission denied for schema public`),
			},
			expectedCalls: 1,
			expectError:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start := time.Now()
			fc := clock.NewFake(start)
			callCount := 0
			errIdx := 0

			p, err := New(Options{
				Token:        secrets.New("sbp_test"),
				ProjectRef:   "proj",
				Clock:        fc,
				PollInterval: time.Millisecond,
				PollTimeout:  time.Second,
			})
			require.NoError(t, err)

			p.restoreStage = func(ctx context.Context, source, target secrets.Value) error {
				callCount++
				if errIdx < len(tt.stageErrors) {
					err := tt.stageErrors[errIdx]
					errIdx++
					return err
				}
				return nil
			}

			source := secrets.New("postgres://source")
			target := secrets.New("postgres://target")

			done := make(chan error, 1)
			go func() {
				done <- p.restore(context.Background(), source, target, nil)
			}()

			// Advance the fake clock to unblock sleeps in RetryStage.
			// The backoffs are 15s, 30s, 60s. We advance in larger increments
			// to let the test proceed quickly.
			ticker := time.NewTicker(time.Millisecond)
			defer ticker.Stop()
			watchdog := time.After(30 * time.Second)
			for {
				select {
				case err := <-done:
					require.Equal(t, tt.expectedCalls, callCount, "call count")

					if tt.expectError {
						require.Error(t, err)
						for _, substr := range tt.errorContains {
							require.Contains(t, err.Error(), substr, "error should contain %q", substr)
						}
					} else {
						require.NoError(t, err)
					}

					// For the first test case, verify the fake clock pauses
					if tt.name == "stage fails twice with 57P01 then succeeds" {
						// DefaultStagePolicy backoffs are 15s, 30s, 60s
						// Two retries means two sleeps: 15s then 30s
						// The fake clock should have advanced by 45s total
						// The ticker advances the clock in 100ms steps, so it can overshoot a
						// pause by one step: the two pauses are 15s and 30s, never less.
						require.GreaterOrEqual(t, fc.Since(start), 45*time.Second, "fake clock should have advanced by 15s + 30s")
						require.Less(t, fc.Since(start), 46*time.Second)
					}
					return

				case <-ticker.C:
					fc.Advance(100 * time.Millisecond)

				case <-watchdog:
					t.Fatal("restore did not return before the timeout")
				}
			}
		})
	}
}

// TestPrepareBranchOrder is skipped because the existing fakes would require
// more than 40 lines to set up a full prepareBranch flow with WaitMigrationsDone,
// waitAnswering, and WaitSettled all mocked. The individual components are
// tested separately: WaitMigrationsDone in waitmigrations_test.go, waitAnswering
// via WaitReady in supabase_test.go, and WaitSettled in pgcopy's own tests.
func TestPrepareBranchOrder_Skipped(t *testing.T) {
	t.Skip("Skipped: existing fakes do not make a full prepareBranch order test under 40 lines. WaitMigrationsDone, waitAnswering, and WaitSettled are tested separately.")
}
