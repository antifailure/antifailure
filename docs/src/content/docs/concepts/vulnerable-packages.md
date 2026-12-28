---
title: Vulnerable packages
description: Antifailure looks up the packages in your lockfiles and stops a change that brings in a known vulnerability.
sidebar:
  order: 23
---

`af test` and `af ci` check tracked lockfiles before starting the environment.
Refused forks and documentation-only changes still get this check. It can
download the public advisory database without running any project code.
You also get the results if the environment fails to start. A run limited
to named workflows or checks with `af test --only login` skips this check.

By default, a change fails when it brings in a known vulnerability. If a new
advisory affects a package you already had, you get a warning.

## What it reads

| Language | Files |
| --- | --- |
| JavaScript | `package-lock.json`, `npm-shrinkwrap.json`, `pnpm-lock.yaml`, `yarn.lock` |
| Go | `go.mod` |
| Python | `requirements.txt`, `poetry.lock`, `uv.lock`, `pdm.lock`, `Pipfile.lock`, `pylock.toml` |

It reads every one of them that git tracks, in any folder. It leaves out folders
named `testdata`, `fixtures`, `__fixtures__`, `node_modules` and `vendor`.
The report names the lockfiles skipped in those folders.

When a requirements file names another with `-r` or `-c`, that file is read too.
It has to be in the repository. A lockfile that is a link is not read. The report
names unread files and counts any beyond the first ten. A constraint in a
file included only with `-c` counts when the requirements ask for that package.
A project's `requirements.txt` remains an installation root even when another
project uses it as a constraint. For remote includes the report shows only
the host.

## What counts as brought in

Antifailure compares each lockfile with its contents at the commit where your
branch split from the base branch.

- An upgrade that keeps an old vulnerability is a warning.
- A downgrade that brings one back fails.
- Moving a lockfile or changing package managers preserves the warning for
  an existing vulnerability. One removed copy can account for one new copy.
- A second project that starts to use a vulnerable package fails, even when
  another project here already uses it.

A missing or broken file in your change gets its own warning. It cannot
excuse a vulnerable package that the check read in another entry and
confirmed was absent from the base.

If an unreadable requirements include on the base changed or disappeared,
it might have contained the new pin. The report says it could not tell.
If the same unreadable include is still there unchanged, a new pin in a
readable file still counts. A constraint alone installs nothing.

Conflicting entries on the base affect only the packages they name.
A replacement in `go.work` makes the comparison uncertain only for the
module it replaces in a workspace member.

## Accepting one

Put `antifailure-advisories.yaml` at the top of the repository:

```yaml
allow:
  - id: GHSA-xxxx-xxxx-xxxx
    package: some-package
    expires: 2027-01-31
    reason: We only use it to build the docs, on files we wrote.
```

All four are needed. `id` can be any name the advisory goes by, such as its CVE
number. When the date has passed, the advisory is reported again. An entry your
change adds is a warning even if you have yet to install the package.
The warning lists every new exception that excused a finding first.
Unused new exceptions follow, with a count of any left out.

## What leaves your machine

The lookup sends no package name or version. The run downloads the public
database from [OSV](https://osv.dev) and compares it with your lockfiles on
your own machine. The request tells OSV which language you use.

The report itself can include package names, versions, file paths and reasons
for accepting an advisory. Anyone who can read the report or its pull request
comment can see those details.

The download comes from `osv-vulnerabilities.storage.googleapis.com`. It is
about 30 MB for JavaScript, 30 MB for Python and 12 MB for Go, and a run asks
only for the languages it found. It refuses redirects.

When a download fails, the report counts the unchecked packages by language.
That is a warning, because it is neither a pass nor the fault of your change. An
[air gapped](/docs/enterprise/air-gapped) installation always says so, unless you
allow that address.

## Choosing what each finding does

```yaml
policy:
  security:
    security.supply_chain.known_vuln: fail
    security.supply_chain.known_vuln_before: warn
    security.supply_chain.known_vuln_accepted: warn
    security.supply_chain.known_vuln_not_covered: warn
    security.supply_chain.known_vuln_not_checked: warn
```

These are the defaults.

- `known_vuln` is a vulnerable package this change brings in.
- `known_vuln_before` is one that was here before the change.
- `known_vuln_accepted` is one this change accepts.
- `known_vuln_not_covered` is a package no advisory can be matched with. See
  below.
- `known_vuln_not_checked` is anything that could not be looked at in this run,
  such as a database that did not answer or a lockfile that is broken. An entry
  that says two different things is here too, such as an address of another
  package than its name says. The check also looks up the names it can read.
  So is an advisory whose versions cannot be read, when your change brings in the
  package it is about. When you had that version before, the report only names the
  advisory, and your change can still be ready.

## Packages it cannot answer for

Some packages cannot be matched with an advisory:

- one from git, from a file or from a download, because its name says nothing
  about which code it is
- one without an exact version, such as `django>=4` in a requirements file, when
  no other file pins the version
- the indirect modules of a `go.mod` for a Go version before 1.17, which does not
  list them, and the modules a `go.work` file replaces

When your change adds or alters one of these, the report says that it could not
tell if the change is ready to merge. Take the package from its registry, or look
at it by hand and set `known_vuln_not_covered` to `ignore`. The ones that were
there before are counted in one line and hold nothing up.

Lockfiles such as `Cargo.lock` and `bun.lock` are not read. The report names them.

The run waits ten seconds for the database, and then goes on without it and says
so. A lockfile far larger than any real one is not read, and the report says which
limit it met.

## What it does not find

- Whether your code uses the vulnerable part of a package.
- A vulnerability in Go itself, or in Node or Python. Those come from the version
  you install, which is not in a lockfile.
- A malicious package. OSV keeps those records too, and they are too many to
  download in every run.
- Code that was copied into the repository.

The advisories are from the GitHub Advisory Database, the Python Packaging
Advisory Database and the Go vulnerability database, under
[CC BY 4.0](https://creativecommons.org/licenses/by/4.0/).
