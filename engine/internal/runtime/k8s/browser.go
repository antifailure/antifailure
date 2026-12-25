package k8s

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/remotecommand"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/proxyimage"
)

// BrowserTunnel implements provider.BrowserTunneler with an exec in the sidecar's
// pod. It needs the create verb on pods/exec in the environment's namespace.
func (r *Runtime) BrowserTunnel(ctx context.Context, envID string) (io.ReadWriteCloser, error) {
	failed := func(err error) error { return aferrors.Wrap(err, aferrors.AFRUN040, "detail", err.Error()) }
	namespace := r.namespace(envID)
	pods, err := r.cli.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: LabelComponent + "=" + ComponentProxy})
	if err != nil {
		return nil, failed(err)
	}
	name := ""
	for _, pod := range pods.Items {
		if podReady(pod) {
			name = pod.Name
		}
	}
	if name == "" {
		return nil, failed(fmt.Errorf("the environment has no running egress sidecar"))
	}
	request := r.cli.CoreV1().RESTClient().Post().Resource("pods").Namespace(namespace).Name(name).SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{
			Container: proxyContainer, Command: []string{proxyimage.BinaryPath, "-browser"}, Stdin: true, Stdout: true, Stderr: true,
		}, scheme.ParameterCodec)
	exec, err := remotecommand.NewSPDYExecutor(r.rest, "POST", request.URL())
	if err != nil {
		return nil, failed(err)
	}
	// The connection outlives the call that opened it and ends when it is closed.
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	fromBrowser, toSidecar := io.Pipe()
	answer, fromSidecar := io.Pipe()
	go func() {
		var complaint bytes.Buffer
		err := exec.StreamWithContext(ctx, remotecommand.StreamOptions{Stdin: fromBrowser, Stdout: fromSidecar, Stderr: &complaint})
		if err != nil {
			err = fmt.Errorf("the sidecar did not keep the connection: %w %s", err, r.redactor.String(strings.TrimSpace(complaint.String())))
		}
		_ = fromSidecar.CloseWithError(err)
		_ = fromBrowser.Close()
	}()
	return &tunnel{Reader: answer, Writer: toSidecar, close: func() {
		cancel()
		_ = toSidecar.Close()
		_ = answer.Close()
	}}, nil
}

type tunnel struct {
	io.Reader
	io.Writer
	close func()
}

func (t *tunnel) Close() error { t.close(); return nil }
