package build

import (
	"encoding/json"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/mattn/go-shellwords"
)

// Only fixed package names enter the Dockerfile. Parse command words without
// evaluating substitutions or mistaking arguments such as "echo make" for tools.
type scriptTools map[string]bool

func (tools scriptTools) install() string {
	if len(tools) == 0 {
		return ""
	}
	return "RUN apt-get update && apt-get install -y --no-install-recommends " + strings.Join(slices.Sorted(maps.Keys(tools)), " ") + " && rm -rf /var/lib/apt/lists/*\n"
}

func (tools scriptTools) scan(scripts map[string]string, commands ...string) {
	seen := map[string]bool{}
	for len(commands) > 0 {
		cmd := commands[0]
		commands = commands[1:]
		if seen[cmd] || len(cmd) > 32768 {
			continue
		}
		seen[cmd] = true
		// Position is a rune offset. Bound the number of shell clauses too.
		line := []rune(cmd)
		for n := 0; len(line) > 0 && n < 128; n++ {
			parser := shellwords.Parser{}
			words, err := parser.Parse(string(line))
			if err != nil {
				break
			}
			if parser.Position < 0 {
				line = nil
			} else {
				line = line[parser.Position+1:]
			}
			for len(words) > 0 && (strings.Contains(words[0], "=") || words[0] == "env" || words[0] == "exec" || words[0] == "npx") {
				words = words[1:]
			}
			if len(words) == 0 {
				continue
			}
			program := path.Base(words[0])
			switch program {
			case "make", "git", "python3", "bash", "curl", "gcc", "g++":
				tools[program] = true
			case "node-gyp":
				tools["make"], tools["python3"], tools["g++"] = true, true, true
			case "npm", "pnpm", "yarn", "bun":
				args := words[1:]
				if len(args) > 0 && (args[0] == "run" || args[0] == "run-script") {
					args = args[1:]
				}
				if len(args) > 0 {
					for _, prefix := range []string{"pre", "", "post"} {
						if script := scripts[prefix+args[0]]; script != "" {
							commands = append(commands, script)
						}
					}
				}
			}
		}
	}
}

func (mgr *nodeManager) scriptTools(fs fileSet, dir string, scripts map[string]string, start string) {
	mgr.depsTools, mgr.runTools = scriptTools{}, scriptTools{}
	hooks := func(s map[string]string) {
		for _, hook := range []string{"preinstall", "install", "postinstall", "preprepare", "prepare", "postprepare"} {
			if cmd := strings.TrimSpace(s[hook]); cmd != "" {
				mgr.early = true
				mgr.depsTools.scan(s, cmd)
			}
		}
	}
	hooks(scripts)
	if dir != "" && dir != "." && !fs.Has(at(dir, mgr.lockfile)) {
		var root struct{ Scripts map[string]string }
		if raw, ok := fs.Read("package.json"); ok && json.Unmarshal(raw, &root) == nil {
			hooks(root.Scripts)
		}
	}
	if fs.Has(at(dir, "binding.gyp")) && scripts["install"] == "" && scripts["preinstall"] == "" {
		mgr.early = true
		mgr.depsTools.scan(nil, "node-gyp rebuild")
	}
	mgr.runTools.scan(scripts, start)
	mgr.makeStart = mgr.runTools["make"]
	if scripts["build"] != "" {
		mgr.runTools.scan(scripts, "npm run build")
	}
}

// Make targets can write next to their inputs. Owning /app only lets
// node create new directories, not write inside the ones already copied.
func (mgr nodeManager) copySource(args string) string {
	if mgr.makeStart {
		if rest, ok := strings.CutPrefix(args, "--from=deps "); ok {
			return "COPY --from=deps --chown=node:node " + rest + "\n"
		}
		return "COPY --chown=node:node " + args + "\n"
	}
	return "COPY " + args + "\n"
}
