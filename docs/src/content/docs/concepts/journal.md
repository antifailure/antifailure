---
title: Cleanup
description: How Antifailure removes everything it created, and what to do when something is left behind.
sidebar:
  order: 8
---

Antifailure creates containers, networks and database branches for each
environment. It writes each one to a cleanup log, called the journal, before it
creates it. `af down` uses the log to remove them all, even after a crash.

```sh
af down                            # remove this branch's environment
af env list                        # what is running, read from Docker
af env prune --older-than 0s       # list every environment; nothing is removed
af env prune --older-than 0s --yes # remove what that listed
```

**`af env prune` does not remove databases.** It removes containers and networks. Use
`af down` in the project to remove the database too.

**`af env prune` covers every project on this machine**, so read the list before you
add `--yes`. Without `--older-than`, it only covers environments older than a day.

## When something could not be removed

`af down` tries every resource and names the ones that are left:

```
AF-RUN-030 The environment was not completely removed. Resources left: 2.
  Next: Run 'af down' again once the provider is reachable. The cleanup log
  remembers what is left.
```

It exits with code 10. Fix the cause and run `af down` again. This is safe to repeat.

## When Docker is not running

`af down` still removes the database branch and other hosted databases first, because
those can cost money. It then checks Docker for up to 10 seconds. If Docker does not
answer, the containers, networks and volumes stay in the log:

```
AF-RUN-030 The environment was not completely removed. Resources left: 1.
  runtime test-env: the container runtime did not answer (AF-RUN-002: The Docker daemon at unix:///var/run/docker.sock could not be reached.), so this environment's containers, networks and volumes were not removed and are still recorded. Start Docker, then run: af down --branch feature-x
```

Start Docker and run the command it prints.

## When another run holds the lock

Only one `af` command can change a branch's environment at a time in one checkout:

```
AF-RUN-003 Another Antifailure process holds the lock for this branch (process
4821, since 12:04).
  Next: Wait for it to finish, or stop it and run 'af down' to clean up.
```

## Where the log is stored

The log is in `.antifailure/state.db`, in your repository. `af doctor` checks that the
folder is writable and private. Keep `.antifailure/` in `.gitignore`, which `af init`
does for you. The file holds no secrets.

If the file is damaged, the next command that opens it moves it to
`state.db.corrupt.<time>` in the same folder and starts an empty one. It prints
`AF-RUN-011` once, on stderr, with the path of the old file. The command then carries on
and keeps its own exit code.

**The new log does not know about environments that are already running.** To clean up:

1. Run `af env list`. It shows what is still running, for every project on this machine.
2. Run `af down --branch <branch>` in this repository for each branch you want to remove.
3. On Neon or Xata, delete leftover branches in the provider's dashboard. `af down`
   cannot find them without the old log.

Related: [the local runtime](/docs/guides/local-runtime), [providers](/docs/providers/overview).
