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
AF-RUN-030 The app copy was not completely removed. Resources left: 2.
  Next: Fix the reason given for each one, then run 'af down' again.
```

It exits with code 10. The cleanup log remembers what is left, so it is safe to run
`af down` again.

## When Docker is not running

`af down` still removes the database branch and other hosted databases first, because
those can cost money. It then checks Docker for up to 10 seconds. If Docker does not
answer, the containers, networks and volumes stay in the log:

```
AF-RUN-030 The app copy was not completely removed. Resources left: 1.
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

## When the log is part of the repository

`af` uses only a log that it wrote on this machine. When git tracks the log, or
any other file of `af`'s own state in `.antifailure`, or when one of them is a
link, commands stop with `AF-RUN-056`. The message names the file and gives the
command that takes it out of git. `af` never deletes the file itself.

`af down` still removes the environment, because it finds containers by their
labels. With a database on the local Docker nothing is left, and it exits 0. A
database at a hosted provider, or a datastore of a provider that you registered, may
only be named in the log. With one of those, `af down` exits 10 and asks you to look
there.

An archive of a project, such as a zip file without a `.git` folder, is different. `af`
cannot see there that a state file came with the archive, so it believes that file.

## When two checkouts share a name

An environment's name comes from the project name and the branch. A CI job for a pull
request on GitLab, Bitbucket, Azure Pipelines or Jenkins uses `pr:` and the number, such
as `pr:42`, in place of the branch. No branch can have that name, because git allows no
colon in one. On GitHub Actions, and in a GitLab job for a branch, the name stays that of
the branch. `AF_BRANCH` sets another name for every command.

On local Docker, the name also depends on the folder that holds `antifailure.yaml`.
Two clones on the same branch can run side by side. A link to the same folder still
opens the same copy. On a cluster and in a CI job every checkout uses the same name, so
one job can remove what another one started. `af` knows a CI job by the variables of the
CI system. On a system it does not know, set `CI=true`.

An older `af` gave every checkout the same name on local Docker too. A copy of yours with
that name keeps it until you remove it, and the next one gets the new name. When nobody
can tell who made a copy with the old name, `af up` and `af down` stop with `AF-RUN-058`
and leave it there. If it is yours, `af down --take-over` removes it. `af down` removes
every copy this checkout has of the branch, under the old name and the new one.

You can move or rename the folder. Its `.antifailure` folder remembers where it was, so
`af` still finds the copy you started before. The labels name the old folder, so that
copy also needs `af down --take-over`. Do not delete `.antifailure` before that.
Without it `af` cannot know that the copy was yours, and `af down` says nothing about it.
You then find its containers, the database too, with
`docker ps --all --filter label=dev.antifailure.managed`, and remove them by hand.

Each container, network and volume, each namespace on Kubernetes, and each branch in a
ClickHouse or MySQL datastore carries a label for the checkout that made it. `af up` and
`af down` stop with `AF-RUN-057` when the environment belongs to another folder, and
leave it as it is. A database on [your own Postgres server](/docs/providers/pgurl)
carries the same mark. Another worktree of one repository counts as another checkout. On
GitHub Actions and GitLab CI the repository is the owner, so a later job can remove what
an earlier one started. On another CI system whose agents change, use
`af down --take-over`.

When Docker or the cluster does not answer, `af` cannot see whose environment it is.
`af up` then stops, and `af down` leaves the environment and the local ClickHouse and
MySQL databases, names what is left, and exits 10. A branch at a datastore provider that
you registered is only removed when this checkout's own log says that it made it.

Neon, Xata, Database Lab and a database provider that you registered do not keep a mark
of the checkout. There `af down` deletes a database only when this checkout's own log
says that it was made here. If it was only found, for example because a colleague works
on the same git branch, `af down` leaves it and names it. `--take-over` does not change
that. When nobody uses it any more, delete it where your databases are hosted.

Sometimes `af` cannot tell whether it made the database, for example because it was stopped
at that moment. Then `af down` leaves the database too, names it, and exits 10 until it is
gone. `af ci` shows it in its report and does not fail the change for it.

`af up --fresh` follows the same rules, and it also stops while another command or
somebody else is using the database. When it stops for one of these reasons, the old
database is still there.

When no folder can be found for an environment, the code is `AF-RUN-058`. That is the
case for one that an older `af` started, or whose folder was moved or deleted. If it is
yours, remove it with:

```sh
af down --take-over
```

`af env prune --yes` and `af env reap --yes` work on the whole machine, so they remove
the environments of every checkout that they listed.
