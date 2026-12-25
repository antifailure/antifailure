package detect

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	dockerRunRe   = regexp.MustCompile(`(?i)^\s*RUN\s+(.+)$`)
	dockerStageRe = regexp.MustCompile(`(?i)^\s*FROM\s+(?:--\S+\s+)*(\S+)(?:\s+AS\s+(\S+))?`)
	dockerArgRe   = regexp.MustCompile(`(?i)^\s*ARG\s+(.+)$`)
	argReference  = regexp.MustCompile(`\$\{(\w+)(?::?-([^${}]*))?\}|\$(\w+)`)
	bindMountRe   = regexp.MustCompile(`--mount=(\S+)`)
)

// TakesCheckout reports whether the image a Dockerfile builds holds anything
// from the build context, and which image it starts from.
//
// A Dockerfile that is only "FROM ghcr.io/acme/app:latest" builds, and what it
// builds is the published image. So the stages the final one uses are followed,
// and one of them has to copy, add or mount something from the checkout. Text that
// cannot be read as a Dockerfile is given the benefit of the doubt.
//
// args are the manifest's build arguments. As in Docker, they and the defaults
// stand in a FROM only when an ARG before the first FROM names them.
func TakesCheckout(body, target string, args map[string]string) (takes bool, base string) {
	type stage struct {
		from  string
		uses  []string
		takes bool
	}
	var stages []stage
	index := map[string]int{}
	global := map[string]string{}
	for _, line := range logicalLines(body) {
		if m := dockerArgRe.FindStringSubmatch(line); m != nil && len(stages) == 0 {
			for _, word := range strings.Fields(m[1]) {
				name, value, known := strings.Cut(word, "=")
				if given, ok := args[name]; ok {
					value, known = given, true
				}
				if known {
					global[name] = fillArgs(strings.Trim(value, `"'`), global)
				}
			}
			continue
		}
		if m := dockerStageRe.FindStringSubmatch(line); m != nil {
			m[1] = fillArgs(strings.Trim(m[1], `"'`), global)
			if m[2] != "" {
				index[strings.ToLower(m[2])] = len(stages)
			}
			stages = append(stages, stage{from: m[1], uses: []string{m[1]},
				// Its base copies the checkout by itself, with ONBUILD.
				takes: strings.Contains(m[1], "onbuild")})
			index[strconv.Itoa(len(stages)-1)] = len(stages) - 1
			continue
		}
		if len(stages) == 0 {
			continue
		}
		s := &stages[len(stages)-1]
		if m := dockerCopyRe.FindStringSubmatch(line); m != nil {
			from, local := copyFrom(m[2])
			if from != "" {
				s.uses = append(s.uses, from)
			}
			s.takes = s.takes || local
		}
		if m := dockerRunRe.FindStringSubmatch(line); m != nil {
			for _, mount := range bindMountRe.FindAllStringSubmatch(m[1], -1) {
				from, local := mountFrom(mount[1])
				if from != "" {
					s.uses = append(s.uses, from)
				}
				s.takes = s.takes || local
			}
		}
	}
	if len(stages) == 0 {
		return true, ""
	}
	last := len(stages) - 1
	if i, ok := index[strings.ToLower(target)]; ok && target != "" {
		last = i
	}
	seen := map[int]bool{}
	var visit func(int) bool
	visit = func(i int) bool {
		if seen[i] {
			return false
		}
		seen[i] = true
		if stages[i].takes {
			return true
		}
		for _, name := range stages[i].uses {
			// A stage is only ever named after it is written.
			if j, ok := index[strings.ToLower(name)]; ok && j < i && visit(j) {
				return true
			}
		}
		return false
	}
	base = stages[last].from
	for i := last; ; {
		j, ok := index[strings.ToLower(stages[i].from)]
		if !ok || j >= i {
			break
		}
		i, base = j, stages[j].from
	}
	return visit(last), base
}

// fillArgs puts the arguments into a text. One without a value stays as it is
// written, so that nobody takes what is left for a name.
func fillArgs(text string, args map[string]string) string {
	return argReference.ReplaceAllStringFunc(text, func(ref string) string {
		m := argReference.FindStringSubmatch(ref)
		if value := args[m[1]+m[3]]; value != "" {
			return value
		}
		if m[2] != "" {
			return m[2]
		}
		return ref
	})
}

// copyFrom reads one COPY or ADD: the stage or image it copies out of, or whether
// it copies from the checkout. Text written in the Dockerfile itself and an
// address are neither.
func copyFrom(args string) (from string, local bool) {
	for _, f := range strings.Fields(args) {
		if name, ok := strings.CutPrefix(strings.ToLower(f), "--from="); ok {
			return name, false
		}
	}
	for _, source := range copySourcesOf(args) {
		if !strings.HasPrefix(source, "<<") && !strings.Contains(source, "://") && !strings.HasPrefix(source, "git@") {
			return "", true
		}
	}
	return "", false
}

// mountFrom reads one RUN --mount in the same way. Only a bind mount can hold
// the checkout, and with no from it does. Bind is what a mount is by default.
func mountFrom(options string) (from string, local bool) {
	kind := "bind"
	for _, o := range strings.Split(options, ",") {
		key, value, _ := strings.Cut(o, "=")
		switch strings.ToLower(key) {
		case "type":
			kind = strings.ToLower(value)
		case "from":
			from = value
		}
	}
	return from, kind == "bind" && from == ""
}
