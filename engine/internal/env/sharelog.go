package env

import (
	"errors"
	"maps"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// shareLog is the part of a program's output that may go into a report, an event or an
// error. When that is not all of it, a person at their own terminal reads the whole
// there, once. The log of a CI run is for everybody who can read the project.
func (o *Orchestrator) shareLog(output string) string {
	whole := o.hide(redact.PlainText(output))
	shared := redact.Log(whole)
	if shared != whole && !InCI(o.getenv) {
		if _, again := o.shown.LoadOrStore(whole, true); !again {
			o.progress(whole)
		}
	}
	return shared
}

// shareStart is shareLog for what a runtime says about a start, whichever runtime it is.
func (o *Orchestrator) shareStart(env provider.Env, err error) (provider.Env, error) {
	said := ""
	var coded *aferrors.Error
	if errors.As(err, &coded) && coded.Code() == aferrors.AFRUN005 {
		said = err.Error()
		clean := *coded
		clean.Fields = maps.Clone(coded.Fields)
		clean.Fields["code"] = o.shareLog(coded.Fields["code"])
		err = &clean
	}
	for i := range env.Services {
		if s := &env.Services[i]; said != "" && s.Detail == said {
			s.Detail = err.Error()
		} else {
			s.Detail = o.shareLog(s.Detail)
		}
	}
	return env, err
}
