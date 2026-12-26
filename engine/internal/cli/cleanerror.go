package cli

import (
	"errors"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

// cleanedError is an error with its secrets taken out. A database, a build or a
// container chose part of what it says, and a password can be in there.
//
// The error it was made from is still under it, for a caller that asks what kind
// it is, and never to be printed.
type cleanedError struct {
	says  string
	clean func(string) string
	err   error
}

// cleanError takes the secrets out of what err says. The code, the exit status
// and errors.Is stay as they were.
func cleanError(err error, clean func(string) string) error {
	if err == nil {
		return nil
	}
	return &cleanedError{says: clean(err.Error()), clean: clean, err: err}
}

func (e *cleanedError) Error() string { return e.says }

func (e *cleanedError) Unwrap() error { return e.err }

// As gives a coded error with its fields and its cause cleaned too. Those are
// what the terminal and the JSON document print.
func (e *cleanedError) As(target any) bool {
	to, ok := target.(**aferrors.Error)
	if !ok {
		return false
	}
	var coded *aferrors.Error
	if !errors.As(e.err, &coded) {
		return false
	}
	out := *coded
	out.Op = e.clean(coded.Op)
	out.Fields = make(map[string]string, len(coded.Fields))
	for k, v := range coded.Fields {
		out.Fields[k] = e.clean(v)
	}
	out.Err = cleanError(coded.Err, e.clean)
	*to = &out
	return true
}
