package local

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/proxyimage"
)

// BrowserTunnel implements provider.BrowserTunneler with an exec in the sidecar.
func (r *Runtime) BrowserTunnel(ctx context.Context, envID string) (io.ReadWriteCloser, error) {
	failed := func(err error) error { return aferrors.Wrap(err, aferrors.AFRUN040, "detail", err.Error()) }
	created, err := r.cli.ExecCreate(ctx, proxyName(envID), client.ExecCreateOptions{
		Cmd: []string{proxyimage.BinaryPath, "-browser"}, AttachStdin: true, AttachStdout: true, AttachStderr: true,
	})
	if err != nil {
		return nil, failed(err)
	}
	attached, err := r.cli.ExecAttach(ctx, created.ID, client.ExecAttachOptions{})
	if err != nil {
		return nil, failed(err)
	}
	out, in := io.Pipe()
	var once sync.Once
	hangUp := func() { once.Do(attached.Close) }
	go func() {
		// The two streams arrive as one, and only the first is the sidecar's answer.
		answer := &counted{w: in}
		var complaint bytes.Buffer
		_, err := stdcopy.StdCopy(answer, &complaint, attached.Reader)
		if err == nil && answer.n == 0 && complaint.Len() > 0 {
			err = fmt.Errorf("the sidecar did not take the connection: %s", r.redactor.String(strings.TrimSpace(complaint.String())))
		}
		_ = in.CloseWithError(err)
		hangUp()
	}()
	return &tunnel{Reader: out, Writer: attached.Conn, close: func() {
		hangUp()
		_ = out.Close()
	}}, nil
}

type tunnel struct {
	io.Reader
	io.Writer
	close func()
}

func (t *tunnel) Close() error { t.close(); return nil }

// counted knows whether anything was written.
type counted struct {
	w io.Writer
	n int64
}

func (c *counted) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}
