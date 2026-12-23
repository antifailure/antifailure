// Package confine starts a program that cannot reach anything but what it is
// given: some directories to read, some to write in, and one port on this
// machine to call.
//
// Antifailure tries a customer's own programs in ways nobody wrote down, so one
// of them could delete or publish something for real. A list of words that sound
// dangerous is not enough to prevent that. The kernel is: this process gives up
// its own rights and then becomes the program, so the program, and everything it
// starts, never had them. Nothing inside can take them back.
//
// It needs no privilege and nothing installed. Where the kernel cannot do it
// there is an error and no program is started.
package confine

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Word is the first argument that makes the engine's binary do this and nothing
// else. It is not a command: the runner says it, never a person.
const Word = "__confine"

// ErrUnsupported is a machine whose kernel cannot confine a program.
var ErrUnsupported = errors.New("this machine cannot confine a program")

// Spec is what the program may reach. Everything else is refused.
type Spec struct {
	// Read and Write are paths, with everything under them.
	Read  []string `json:"read"`
	Write []string `json:"write"`
	// Port is the one TCP port it may connect to. Zero is none.
	Port uint16 `json:"port"`
	// Term is the TERM the program gets. Whoever starts this process gives it
	// another one, "dumb", and CI, which the program does not get: the engine's own libraries ask a terminal about its
	// colours when they are loaded, and would wait for the answer and read what
	// is typed for the program.
	Term    string   `json:"term"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

// Main reads a Spec from its one argument and becomes the program. It returns
// only when that did not happen, with a status no program is likely to use.
func Main(args []string, stderr io.Writer) int {
	const failed = 125
	if len(args) != 1 {
		_, _ = fmt.Fprintln(stderr, "af: confine: one specification is needed")
		return failed
	}
	var s Spec
	err := json.Unmarshal([]byte(args[0]), &s)
	if err == nil {
		err = become(s)
	}
	_, _ = fmt.Fprintln(stderr, "af: confine:", err)
	return failed
}
