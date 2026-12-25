package env

import (
	"context"
	"fmt"
	"time"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/servicehealth"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// ServiceWatch follows this environment's services until Close.
type ServiceWatch struct {
	*servicehealth.Watcher
	close func()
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
	w := &ServiceWatch{Watcher: servicehealth.Watch(src, o.envID, time.Now, o.opts.Redactor), close: closeRuntime}
	w.Look(ctx, servicehealth.Repeated)
	return w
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
