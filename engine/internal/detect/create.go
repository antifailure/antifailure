package detect

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Recognise a whole command, not a mention in prose or a substring
// of a command that resets data. Never copy flags or a shell expansion.
var (
	createPython = regexp.MustCompile(`^(?:(?:python3? )?(?:(?:\./|/app/)?manage\.py) (?:database create_tables|create_db|create-tables)|flask (?:create-db|create-tables)|(?:make |\./)?(?:create_db|create-tables))$`)
	createRails  = regexp.MustCompile(`^(?:bundle exec )?(?:bin/)?(?:rake|rails) db:(?:schema:load|setup)$`)
	createPrisma = regexp.MustCompile(`^(?:(?:npx|yarn|pnpm|pnpm exec|bunx) )?prisma db push$`)
	composeRun   = regexp.MustCompile(`^docker(?: |-)compose (?:run|exec) (?:--rm )?([\w.-]+) (.+)$`)
)

func createCommand(migrate, cmd string) string {
	cmd = strings.TrimPrefix(strings.Join(strings.Fields(cmd), " "), "exec ")
	switch migrate {
	case "python manage.py db upgrade", "alembic upgrade head":
		if createPython.MatchString(cmd) {
			if strings.HasPrefix(cmd, "manage.py ") {
				return "python " + cmd
			}
			return cmd
		}
	case "bin/rails db:migrate":
		if createRails.MatchString(cmd) {
			return cmd
		}
	case "npx prisma migrate deploy":
		if createPrisma.MatchString(cmd) {
			return cmd
		}
	}
	return ""
}

// A Compose startup chain must not repeat the create step when the
// database already has tables. Extract only a leading, guarded sequence.
func splitCreate(s *schema.Service) string {
	line := &s.Command
	if len(s.Args) == 3 && (path.Base(s.Args[0]) == "sh" || path.Base(s.Args[0]) == "bash") && s.Args[1] == "-c" {
		line = &s.Args[2]
	}
	first, rest, ok := strings.Cut(*line, "&&")
	if !ok {
		return ""
	}
	cmd := createCommand(s.Migrate, first)
	if cmd == "" {
		return ""
	}
	if upgrade, start, ok := strings.Cut(rest, "&&"); ok && strings.TrimSpace(upgrade) == s.Migrate {
		rest = start
	}
	if strings.TrimSpace(rest) == "" {
		return ""
	}
	*line = strings.TrimSpace(rest)
	return cmd
}

func draftCreate(r *Repo, s *schema.Service, c *candidate) string {
	if s.Migrate == "" || fromImage(*s) || s.IsHTTPCron() || r.Truncated() {
		return ""
	}
	if cmd := splitCreate(s); cmd != "" {
		return cmd
	}
	// Compose can replace a server CMD with a single setup task. Keep
	// the image's start and run the task only through the table check.
	if c.imageStart && c.compose != nil {
		line := s.Command
		if len(s.Args) > 0 {
			line = strings.Join(s.Args, " ")
		}
		if cmd := createCommand(s.Migrate, line); cmd != "" && cmd != "create_db" && cmd != "create-tables" {
			s.Command, s.Args = "", nil
			return cmd
		}
	}
	dir := normalizeDir(s.Path)
	var choices []string
	consider := func(line string) {
		line = strings.Trim(strings.TrimSpace(line), "`")
		line = strings.TrimPrefix(line, "$ ")
		if m := composeRun.FindStringSubmatch(line); m != nil {
			if sanitizeServiceName(m[1]) != s.Name && !slices.ContainsFunc(c.origins, func(o composeOrigin) bool { return o.name == sanitizeServiceName(m[1]) }) {
				return
			}
			line = m[2]
		}
		first, _, _ := strings.Cut(line, "&&")
		if cmd := createCommand(s.Migrate, first); cmd != "" {
			choices = appendUnique(choices, cmd)
		}
	}
	for _, file := range r.Files() {
		base := strings.ToLower(path.Base(file))
		if isExamplePath(file) || (dir != "" && !strings.HasPrefix(file, dir+"/")) {
			continue
		}
		if slices.Contains(composeNames, base) {
			body, _ := r.ReadString(file)
			for _, svc := range parseCompose(body) {
				if svc.profiled || !slices.Contains(c.origins, composeOrigin{sanitizeServiceName(svc.name), file}) {
					continue
				}
				if len(svc.command) == 3 && svc.command[1] == "-c" {
					consider(svc.command[2])
				} else {
					consider(strings.Join(svc.command, " "))
				}
			}
			continue
		}
		if dirOf(file) != dir && !slices.Contains([]string{"bin", "scripts", "docker"}, strings.TrimPrefix(dirOf(file), dir+"/")) {
			continue
		}
		if base != "makefile" && base != "readme.md" && base != "readme" && !strings.Contains(base, "entrypoint") {
			continue
		}
		body, ok := r.ReadString(file)
		if !ok {
			continue
		}
		for _, line := range strings.Split(body, "\n") {
			if base == "makefile" && !strings.HasPrefix(line, "\t") {
				continue
			}
			consider(strings.TrimPrefix(line, "\t@"))
		}
	}
	// Prefer the actual implementation over a dispatch word in the README.
	if len(choices) > 1 {
		choices = slices.DeleteFunc(choices, func(x string) bool { return x == "create_db" || x == "create-tables" })
	}
	if len(choices) != 1 {
		return ""
	}
	cmd := choices[0]
	if cmd == "create_db" || cmd == "create-tables" {
		if !r.Exists(path.Join(dir, cmd)) {
			return ""
		}
		cmd = "./" + cmd
	}
	if c.imageStart && len(s.Args) == 1 && (s.Args[0] == "create_db" || s.Args[0] == "create-tables") {
		s.Args = nil
	}
	return cmd
}
