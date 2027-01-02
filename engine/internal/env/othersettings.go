package env

import (
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// otherSettings says why the version at rev would have run with other settings than
// this change, or nothing when they are the same.
//
// baselineOrchestrator gives the base the code of rev and everything else of the
// change: antifailure.yaml, .env, the mock answers and the data. That keeps a
// comparison about the code. It also means that a call, a crash or a query that only
// a new setting causes happens on the base as well, and there it is no sign of age.
// What cannot be read counts as different, because a wrong "it was there before"
// hides a problem.
func (o *Orchestrator) otherSettings(ctx context.Context, rev string) string {
	return o.settingsUnlike(ctx, rev, false)
}

// settingsUnlike is otherSettings. With ownSeed the version at rev filled its database
// with its own scripts, so those are no difference. Both were also started from here with
// the same variables, so a file under .github is none either.
func (o *Orchestrator) settingsUnlike(ctx context.Context, rev string, ownSeed bool) string {
	const unread = "the " + manifest.FileName + " of the base branch could not be read"
	root := o.opts.Root
	prefix, err := gitShowPrefix(ctx, root)
	if err != nil {
		return unread
	}
	text, ok, _ := change.FileAtRef(ctx, root, rev, prefix+manifest.FileName)
	if !ok {
		if absent, err := absentAtRef(ctx, root, rev, prefix+manifest.FileName); err == nil && absent {
			return "the base branch has no " + manifest.FileName
		}
		return unread
	}
	was, err := manifest.Parse([]byte(text), prefix+manifest.FileName, root)
	if err != nil {
		return unread
	}
	is, err := manifest.Load(filepath.Join(root, manifest.FileName))
	if err != nil {
		return "the " + manifest.FileName + " of this change could not be read again"
	}
	if !reflect.DeepEqual(was, is) {
		return manifest.FileName + " is different in this change"
	}
	if ownSeed && is.Database != nil {
		is.Database.Seed = ""
	}
	// From the top of the repository, against the files as they are on disk.
	out, err := projectgit.Output(ctx, root, "diff", "--name-only", "--no-renames", "-z", rev, "--")
	if err != nil {
		return "the files of the base branch could not be compared"
	}
	for _, file := range strings.Split(string(out), "\x00") {
		if ownSeed && strings.HasPrefix(file, ".github/") {
			continue
		}
		if file != "" && givenToBoth(is, file, strings.TrimPrefix(file, prefix)) {
			return file + " is different in this change"
		}
	}
	return ""
}

// published names the services that run a published image. The manifest names the
// image, so the base gets the one of this change with its code. One that is external
// holds no code of this project. sameCode says that no service is left whose code can
// differ, or is empty.
func (o *Orchestrator) published() (names []string, sameCode string) {
	built := false
	for _, s := range o.opts.Manifest.Services {
		if _, published := o.publishedImage(s); !published {
			built = true
		} else if s.Build == nil || !s.Build.External {
			names = append(names, s.Name)
		}
	}
	if !built {
		sameCode = "both versions ran the same code: every service that is not marked external: true runs a published image"
	}
	return names, sameCode
}

// sets is whether a file can set values for the services from outside. Under .github
// that is every file but the ones about people and issues.
func sets(file string) bool {
	if !strings.HasPrefix(file, ".github/") {
		return change.IsPipeline(file)
	}
	return !forPeople(strings.TrimPrefix(file, ".github/"))
}

// forPeople is whether a file under .github is only about people, issues and pull
// requests. name is its path in that folder. A workflow or an action can read any file
// beside it, so nothing in their folders is, whatever it is called.
func forPeople(name string) bool {
	if strings.HasPrefix(name, "workflows/") || strings.HasPrefix(name, "actions/") {
		return false
	}
	return name == "CODEOWNERS" || name == "FUNDING.yml" || name == "dependabot.yml" || strings.HasSuffix(name, ".md") ||
		strings.HasPrefix(name, "ISSUE_TEMPLATE/") || strings.HasPrefix(name, "PULL_REQUEST_TEMPLATE")
}

// slashed is a path of the manifest as git writes it.
func slashed(p string) string { return filepath.ToSlash(filepath.Clean(p)) }

// givenToBoth is whether both versions get this file from the change, besides the
// manifest. file is its path in the repository, and rel the one from the manifest.
func givenToBoth(m *schema.Manifest, file, rel string) bool {
	// The first two hold values for the services, and the third can set them.
	if rel == ".env" || strings.HasPrefix(rel, StateDir+"/") || sets(file) {
		return true
	}
	if m.Egress != nil {
		for _, r := range m.Egress.Rules {
			if r.Fixtures != "" && strings.HasPrefix(rel+"/", slashed(r.Fixtures)+"/") {
				return true
			}
		}
	}
	var commands []string
	if m.HasPostgres() && m.Database != nil {
		rules := manifest.DefaultMaskingRules
		if m.Database.MaskingRules != "" {
			rules = m.Database.MaskingRules
		}
		if slashed(rules) == rel {
			return true
		}
		commands = append(commands, m.Database.Seed)
	}
	if m.Auth != nil {
		commands = append(commands, m.Auth.Seed)
	}
	for _, c := range commands {
		if seeds(c, rel) {
			return true
		}
	}
	return false
}

// seeds is whether a command that fills the data, which runs in the checkout of the
// change on both sides, names a file, its folder or a script beside it. It
// does not follow scripts. A call that is excused wrongly was still refused, and stays
// in the report as a warning.
func seeds(command, rel string) bool {
	if strings.Contains(command, rel) {
		return true
	}
	words := strings.FieldsFunc(command, func(r rune) bool { return strings.ContainsRune(" \t\n\"'=;&|<>()", r) })
	return slices.ContainsFunc(words, func(w string) bool {
		w = slashed(w)
		beside := slashed(filepath.Dir(w))
		return filepath.Base(w) == filepath.Base(rel) || strings.HasPrefix(rel, w+"/") ||
			strings.HasPrefix(rel, beside+"/") ||
			filepath.Base(rel) == "package.json" && slices.Contains([]string{"npm", "pnpm", "yarn", "npx", "bun"}, w)
	})
}
