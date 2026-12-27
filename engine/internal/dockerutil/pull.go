package dockerutil

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/client"

	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/pkg/airgap"
	"github.com/antifailure/antifailure/engine/pkg/secret"
)

// pullAttempts is how often a pull is made when it keeps failing in a way that
// can pass by itself, and pullWait is the pause after the first failure. The
// pause doubles.
const (
	pullAttempts = 3
	pullWait     = time.Second
)

// ImagePuller is the one method PullImage needs.
type ImagePuller interface {
	ImagePull(ctx context.Context, ref string, opts client.ImagePullOptions) (client.ImagePullResponse, error)
}

// PullImage fetches an image and returns why it could not.
//
// THE STREAM CARRIES THE FAILURE. The daemon answers a pull with 200 as soon as
// it starts, and a network fault, a registry's limit or a tag that does not
// exist is a message further down the body. A caller that throws the body away
// learns only that the image is not there afterwards.
//
// A failure of the network or of the registry's servers is tried again. An
// answer about the image is not, because it will be the same answer, and a
// registry that limits pulls counts every one.
//
// heard, when it is not nil, is told each distinct status once.
func PullImage(ctx context.Context, cli ImagePuller, ref string, heard func(status string)) error {
	said := map[string]bool{}
	tell := func(status string) {
		if status = strings.TrimSpace(status); heard != nil && status != "" && !said[status] {
			said[status] = true
			heard(status)
		}
	}
	for attempt, wait := 1, pullWait; ; attempt, wait = attempt+1, wait*2 {
		err := pullOnce(ctx, cli, ref, tell)
		if err == nil {
			return nil
		}
		err = &pullError{text: withoutCredentials(err.Error()), cause: err}
		if !canPass(err, ref) {
			return err
		}
		if attempt == pullAttempts {
			return fmt.Errorf("%w (tried %d times)", err, attempt)
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			if errors.Is(err, ctx.Err()) {
				return err
			}
			// Both facts: that the caller stopped it, and what had gone wrong.
			return fmt.Errorf("%w (%w)", err, ctx.Err())
		case <-timer.C:
		}
	}
}

// pullOnce makes one pull and reads its progress to the end, because the image
// is only partly there until then.
//
// It reads the messages itself. The client's own Wait looks at errorDetail
// alone, and a daemon that sends only the older error field would be heard as a
// pull that succeeded.
//
// The air gap is asked here as well as by the callers. They ask first to say it
// in their own words, and one that forgets still reaches no registry.
func pullOnce(ctx context.Context, cli ImagePuller, ref string, heard func(string)) error {
	if err := airgap.CheckImage(airgap.SiteImagePull, ref); err != nil {
		return err
	}
	body, err := cli.ImagePull(ctx, ref, client.ImagePullOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()
	for dec := json.NewDecoder(body); ; {
		var msg struct {
			Status string `json:"status"`
			Error  string `json:"error"`
			Detail struct {
				Message string `json:"message"`
			} `json:"errorDetail"`
		}
		if err := dec.Decode(&msg); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			// A stream cut off part way is not a finished pull.
			return fmt.Errorf("reading the pull's progress: %w", err)
		}
		if msg.Detail.Message != "" {
			return errors.New(msg.Detail.Message)
		}
		if msg.Error != "" {
			return errors.New(msg.Error)
		}
		heard(msg.Status)
	}
}

// pullError shows a failure without credentials and keeps the original for
// errors.Is.
type pullError struct {
	text  string
	cause error
}

func (e *pullError) Error() string { return e.text }
func (e *pullError) Unwrap() error { return e.cause }

var (
	urlInText = regexp.MustCompile(`https?://[^\s"']*[^\s"':,.;)]`)

	// aboutTheImage is a registry's answer. It wins over passing, because a
	// message can hold both.
	aboutTheImage = regexp.MustCompile(`(?i)not found|manifest unknown|name unknown|denied|unauthorized|` +
		`authentication required|toomanyrequests|too many requests|rate limit`)

	// passing is a failure on the way there, or in the registry's servers. The
	// daemon hands on only the words.
	passing = regexp.MustCompile(`(?i:time-?out|timed out|deadline exceeded|connection reset|` +
		`5\d\d (?:internal server error|bad gateway|service unavailable|gateway time)|http(?: status:?)? 5\d\d)|\bEOF\b`)
)

// withoutCredentials removes what a registry's address can carry: a name and
// password, and the query, which is where a signed download link has its key.
func withoutCredentials(text string) string {
	return redact.New().String(urlInText.ReplaceAllStringFunc(text, secret.RedactURL))
}

// canPass reports whether a pull that failed may succeed when it is made again.
//
// Addresses and the image's own name are left out of what is read, so that an
// image called timeout is not taken for one.
func canPass(err error, ref string) bool {
	text := urlInText.ReplaceAllString(strings.ReplaceAll(err.Error(), ref, ""), "")
	if aboutTheImage.MatchString(text) {
		return false
	}
	return cerrdefs.IsUnavailable(err) || passing.MatchString(text)
}
