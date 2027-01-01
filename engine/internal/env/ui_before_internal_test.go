package env

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/uiinspect"
)

func TestTheRunnerHasTheChangeLookedAtAgain(t *testing.T) {
	fails := false
	var asked []uiinspect.Question
	at, stop, err := serveAgain(t.Context(), func(ctx context.Context, asks []uiinspect.Question, maxMs int64) (json.RawMessage, error) {
		asked = asks
		until, ok := ctx.Deadline()
		require.True(t, ok)
		require.LessOrEqual(t, time.Until(until), askingTime)
		if fails {
			return nil, errors.New("secret-host refused")
		}
		return json.RawMessage(`[{"looks":[[""],null]}]`), nil
	})
	require.NoError(t, err)
	defer stop()
	post := func(token, body string) (int, string) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, at.URL, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = res.Body.Close() }()
		said, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		return res.StatusCode, string(said)
	}
	want := `{"asks":[{"key":"0","ask":{"kind":"x"}}],"maxMs":1000}`
	code, _ := post("wrong", want)
	require.Equal(t, http.StatusUnauthorized, code)
	require.Empty(t, asked)
	code, _ = post(at.Token, `{"asks":[],"maxMs":1000}`)
	require.Equal(t, http.StatusBadRequest, code)
	code, _ = post(at.Token, `{"asks":[{"key":"0","ask":{}}],"maxMs":0}`)
	require.Equal(t, http.StatusBadRequest, code)
	code, said := post(at.Token, want)
	require.Equal(t, http.StatusOK, code)
	require.JSONEq(t, `[{"looks":[[""],null]}]`, said)
	require.JSONEq(t, `{"kind":"x"}`, string(asked[0].Ask))
	fails = true
	code, said = post(at.Token, want)
	require.Equal(t, http.StatusInternalServerError, code)
	require.NotContains(t, said, "secret-host")
}

// A look goes on in the environment of the change, which the next step needs.
func TestALookAtTheChangeEndsWithWhoeverAskedForIt(t *testing.T) {
	begun, ended := make(chan struct{}), make(chan struct{})
	at, stop, err := serveAgain(t.Context(), func(ctx context.Context, _ []uiinspect.Question, _ int64) (json.RawMessage, error) {
		close(begun)
		<-ctx.Done()
		time.Sleep(50 * time.Millisecond)
		close(ended)
		return nil, ctx.Err()
	})
	require.NoError(t, err)
	go func() {
		req, _ := http.NewRequestWithContext(context.WithoutCancel(t.Context()), http.MethodPost, at.URL, strings.NewReader(`{"asks":[{"key":"0","ask":{}}],"maxMs":60000}`))
		req.Header.Set("Authorization", "Bearer "+at.Token)
		if res, err := http.DefaultClient.Do(req); err == nil {
			_ = res.Body.Close()
		}
	}()
	<-begun
	stop()
	select {
	case <-ended:
	default:
		t.Fatal("stop came back while the look was still going on")
	}
}
