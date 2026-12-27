package env

import (
	"context"
	"fmt"
	"strings"
	"time"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/servicehealth"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// ServiceWatch follows this environment's services until Close.
type ServiceWatch struct {
	*servicehealth.Watcher
	clean    func(string) string
	share    func(string) string
	withheld func() string
	close    func()
}

// Close releases the runtime the services are read through.
func (w *ServiceWatch) Close() { w.close() }

// WatchServices starts following the services and takes the first look. It
// never fails: a runtime that cannot be asked is a sentence in the reading,
// because nobody having looked must not read as nothing having crashed.
func (o *Orchestrator) WatchServices(ctx context.Context) *ServiceWatch {
	src, closeRuntime, err := o.serviceWatcher(ctx)
	if err != nil {
		src = unwatchable{err: err}
	}
	return o.watchThrough(ctx, src, closeRuntime)
}

// watchThrough learns the values the manifest names before the first line is
// read. The command may not have started the services itself, and a service can
// print one and die before anything else in the run asks for them.
func (o *Orchestrator) watchThrough(ctx context.Context, src provider.ServiceWatcher, closeRuntime func()) *ServiceWatch {
	o.learnSecrets(ctx, nil)
	w := &ServiceWatch{
		Watcher: servicehealth.Watch(src, o.envID, time.Now, o.hide), clean: o.hide, share: o.shareLog, withheld: o.withheld, close: closeRuntime,
	}
	w.Look(ctx, servicehealth.Repeated)
	return w
}

// Reading is what became of the services. It is cleaned once more, because the
// run learns values after a line was read, such as the password of a test user. When
// a declared value could not be read, no line is quoted at all: what is not known
// cannot be taken out.
func (w *ServiceWatch) Reading() servicehealth.Reading {
	r := w.Watcher.Reading()
	why := w.withheld()
	for i := range r.Events {
		if why != "" && len(r.Events[i].Lines) > 0 {
			r.Events[i].Lines, r.Events[i].Withheld = nil, why
		}
		for j, line := range r.Events[i].Lines {
			r.Events[i].Lines[j] = w.clean(line)
		}
		if lines := r.Events[i].Lines; len(lines) > 0 {
			r.Events[i].Lines = strings.Split(w.share(strings.Join(lines, "\n")), "\n")
		}
	}
	for i := range r.Unread {
		r.Unread[i].Why = w.clean(r.Unread[i].Why)
	}
	return r
}

func (o *Orchestrator) serviceWatcher(ctx context.Context) (provider.ServiceWatcher, func(), error) {
	rt, err := o.newRuntime(ctx)
	if err != nil {
		return nil, func() {}, err
	}
	src, ok := rt.(provider.ServiceWatcher)
	if !ok {
		_ = rt.Close()
		return nil, func() {}, aferrors.Coded(aferrors.AFRUN044, "detail",
			fmt.Sprintf("the %s runtime cannot say how a service ended", rt.Name()))
	}
	return src, func() { _ = rt.Close() }, nil
}

// unwatchable answers every look with the reason there is nothing to look at.
type unwatchable struct{ err error }

func (u unwatchable) ServiceInstances(context.Context, string) ([]provider.ServiceInstance, error) {
	return nil, u.err
}

func (u unwatchable) ServiceLog(
	_ context.Context, _ string, _ provider.ServiceInstance, _ bool,
	from provider.LogPosition, _ func(time.Time, string) error,
) (provider.LogPosition, error) {
	return from, u.err
}
