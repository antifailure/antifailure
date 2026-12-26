// Command commandtree prints the top level commands of af as JSON, including
// the hidden ones. tools/surfacelimit counts them.
//
// It lives here because tools is another Go module and cannot import
// engine/internal. It reads the tree the reference page is generated from, and
// runs no command.
package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/antifailure/antifailure/engine/internal/cli"
)

type command struct {
	Name   string `json:"name"`
	Hidden bool   `json:"hidden"`
}

func main() {
	var out []command
	for _, c := range cli.RootForDocs().Commands() {
		out = append(out, command{Name: c.Name(), Hidden: c.Hidden})
	}
	if err := json.NewEncoder(os.Stdout).Encode(out); err != nil {
		fmt.Fprintf(os.Stderr, "commandtree: %v\n", err)
		os.Exit(1)
	}
}
