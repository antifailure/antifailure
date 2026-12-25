---
title: Vulnerable packages
description: Every run looks up the packages in your lockfiles and stops a change that brings in a known vulnerability.
sidebar:
  order: 22
---

Every run reads the lockfiles in your repository and looks for packages with a
known vulnerability. There is nothing to set up.

A change fails when it brings one in. A vulnerability that was there before the
change is a warning. New vulnerabilities are published every day for packages
that have not moved, and that is no reason to stop a change that did not touch
them.

## What it reads

| Language | Files |
| --- | --- |
| JavaScript | `package-lock.json`, `npm-shrinkwrap.json`, `pnpm-lock.yaml`, `yarn.lock` |
| Go | `go.mod` |
| Python | `requirements.txt`, `poetry.lock`, `uv.lock`, `pdm.lock`, `Pipfile.lock`, `pylock.toml` |

It reads every one of them that git tracks, in any folder. It leaves out folders
named `testdata`, `fixtures`, `node_modules` and `vendor`, and the report says
which lockfiles that was.

When a requirements file names another with `-r` or `-c`, that file is read too.
It has to be in the repository. A lockfile that is a link is not read. The report
lists every file that should have been read and was not.

## What counts as brought in

A lockfile is compared with the same lockfile at the commit your change started
from. The change is blamed for a vulnerability that is in the first and was not
in the second. So:

- An upgrade that keeps an old vulnerability is a warning.
- A downgrade that brings one back fails.
- A lockfile you move, or replace with another package manager's, brings nothing
  in.
- A second project that starts to use a vulnerable package fails, even when
  another project here already uses it.

When a lockfile cannot be read at that commit, the report says that its packages
could not be compared. It does not call them old.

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
change adds is a warning, so that somebody reads the reason once.

## What leaves your machine

No package name and no version. The run downloads the public vulnerability
database from [OSV](https://osv.dev) and compares it with your lockfiles on your
own machine. The request says only which of the three languages it is about. So
the names of your private packages stay with you.

The download comes from `osv-vulnerabilities.storage.googleapis.com`. It is
about 30 MB for JavaScript, 30 MB for Python and 12 MB for Go, and a run asks
only for the languages it found.

When the database cannot be reached, the report says that nothing was checked.
That is a warning, because it is neither a pass nor the fault of your change. An
[air gapped](/docs/enterprise/air-gapped/) installation always says so, unless you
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
  package than its name says. Everything it names is looked up as well.

## Packages it cannot answer for

Some packages cannot be matched with an advisory:

- one from git, from a file or from a download, because its name says nothing
  about which code it is
- one without an exact version, such as `django>=4` in a requirements file, when
  no constraints file names the version
- the indirect modules of a `go.mod` for a Go version before 1.17, which does not
  list them
- one in a kind of lockfile this check cannot read, such as `Cargo.lock` or
  `bun.lock`

The report lists them and says that it could not tell if the change is ready to
merge. If your project always has some, look at them by hand and set
`known_vuln_not_covered` to `ignore`. The other findings stay as they are.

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
