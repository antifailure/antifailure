// Command surfacelimit fails when Antifailure asks people to learn more than
// it did before.
//
// Between 1 September and 22 December 2026 the commands grew from 80 to 115
// and the settings from 213 to 383. Each addition was reasonable, and no check
// looked at the total. Vir decided that a new capability works by default
// inside `af test`, and that only he raises a limit.
//
// It counts five things, none of them from a list kept by hand:
//
//	top-level-commands   from the command tree of the built program
//	default-agent-tools  from the first tools/list answer of a running af mcp
//	clients-given-every-tool
//	                     from the map in engine/internal/mcp that names them
//	required-settings    from every "required" in the manifest schema
//	manifest-blocks      from the top level properties of the schema
//
// Above a limit it fails. Below a limit it fails too, and asks for the limit
// to come down. When it cannot build, run or read something it fails with
// "could not count", which is a different answer from "too many".
//
// WHAT IT CANNOT DO. It cannot know who wrote "Vir" in the limit file. A
// raised limit is announced on every run of the change that raises it, and it
// needs a new date and reason. Somebody still has to read that.
//
// A client in that map is left out of default-agent-tools, so the map is held to
// a limit of its own. A client this check does not know, and that gets a longer
// list without being in the map, is not seen.
//
// NOT COUNTED: commands below the top level, flags, optional settings, tools
// an agent has to ask for, commands an embedding binary adds, and a setting
// that Go code demands only in combination with another one.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	base := flag.String("base", "origin/main", "the branch a raised limit is compared with")
	list := flag.Bool("list", false, "print every name behind each count")
	flag.Parse()
	root := "."
	if flag.NArg() > 0 {
		root = flag.Arg(0)
	}
	os.Exit(run(root, *base, *list, os.Getenv("GITHUB_ACTIONS") == "true", os.Stdout, os.Stderr))
}

func run(root, base string, list, onGitHub bool, stdout, stderr io.Writer) int {
	cannot := func(err error) int {
		_, _ = fmt.Fprintf(stderr, "surfacelimit: could not count, so nothing was checked.\n  %v\n", err)
		return 2
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return cannot(err)
	}
	body, err := os.ReadFile(filepath.Join(abs, limitsPath))
	if err != nil {
		return cannot(err)
	}
	limits, err := parseLimits(string(body))
	if err != nil {
		return cannot(err)
	}
	before, err := readBase(abs, base)
	if err != nil {
		return cannot(err)
	}
	counts, err := measure(abs)
	if err != nil {
		var demanded *newDemand
		if errors.As(err, &demanded) {
			_, _ = fmt.Fprintf(stderr, "surfacelimit: %v\n\n", err)
			return 1
		}
		return cannot(err)
	}

	raised, refused := raises(before.limits, limits)
	problems := append(refused, compare(limits, counts, before)...)

	if list {
		for _, k := range kinds {
			_, _ = fmt.Fprintf(stdout, "%s: %s\n", k.key, strings.Join(counts[k.key], " "))
		}
	}
	for _, r := range raised {
		_, _ = fmt.Fprintf(stdout, "surfacelimit: LIMIT RAISED. %s\n", r.text)
		if onGitHub {
			_, _ = fmt.Fprintf(stdout, "::warning file=%s,line=%d,title=A limit only Vir may raise was raised::%s\n",
				limitsPath, r.line, r.text)
		}
	}
	if len(problems) > 0 {
		_, _ = fmt.Fprintf(stderr, "surfacelimit: %s\n", strings.Join(problems, "\n\nsurfacelimit: "))
		return 1
	}
	for _, k := range kinds {
		_, _ = fmt.Fprintf(stdout, "surfacelimit: %d %s, at the limit\n", len(counts[k.key]), k.name)
	}
	return 0
}
