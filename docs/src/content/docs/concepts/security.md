---
title: Security checks
description: How Antifailure routes security check families at exactly what a change touched, and the boundary every finding respects.
sidebar:
  order: 19
---

A security check is an ordinary finding in a new namespace. It rehearses the
change against the sanitized twin the rest of the product already builds, and folds
what it finds into the same verdict, exit code and pull request comment every other
check uses. There is no second pipeline and no second report.

## What a finding carries, and what it never does

A security finding is a `report.Finding`: a rule, a level, a one line title, a
bounded description, a fix, and a location. The rule is the stable name you
grep for and the manifest key that decides what the finding does, both at once,
so `security.authz.idor` is what a report shows, what the manifest configures,
and what a coding agent reads back.

It never carries the value that proved it. The offending request body, the
leaked row, the response and the screenshot stay inside the copy of production
the run drove; the finding reports the location and a bounded, neutralized
description and nothing else. That boundary is the product: these findings come
from real data, so the one place a value must not travel is out of the run.

## Planted values, and who may read them

An object under `security.access.objects` can hold a planted value, the
`canary`. A page or a response that carries one is reported.

Personal data read in a goal of its own declared owner is not reported, if the
same run showed that nobody else gets it. The access check asked for that object
as every persona and as nobody: the owner got it, and everybody else was refused
with a 401, 403 or 404. One exploration also ran as a persona with `login: none`.
With any other answer, or none, the finding stays. A planted secret is always
reported, whoever reads it.

This check sees a leak only where another account or a stranger looked. A value
that somebody else gets on a page nobody tried, or only after an unusual step, is
not reported.

## Routing, so a check runs where the change is

One check runs whatever changed: every run reads the files in the repository for
[leaked keys](/docs/concepts/leaked-keys). It needs no environment, so it also
reports on a run whose environment did not start.

A change to Terraform, Kubernetes or kustomize files is read as well, for what it
would do to [the real setup](/docs/concepts/cloud-setup).

A docs only or test only change routes none of the other security families,
exactly as it routes no workflow today, which is what keeps the check fast. A change to a route runs
the families that read a route; a change to a guard, a policy or a migration
runs the families that read who may do what.

The diff decides which families run. Some of them then test only what changed. Others
look at everything the run reached: the injection checks try every route the
exploration found. The report does not list which parts were chosen or why.

A change to who may do what is its own surface, `auth`, and it is deliberately
broad: authentication and authorization middleware, route guards, the
organisation policy package, the entitlement catalogue and licence gating all route
there. A control is as often evaded by an
absent rule as by a wrong one, so a change anywhere near the security edge is
treated as a security change rather than as ordinary code.

## New sources of packages

When a change touches a dependency file, Antifailure looks for new places
the project gets packages from. For Python it reads requirements and
constraints files, `pyproject.toml`, `uv.lock`, `poetry.lock`, `Pipfile` and
`Pipfile.lock`. It also reads the files that a requirements file pulls in with
`-r` or `-c`. A finding can name any of these sources.

- a package from git, from a download link, or from a folder outside the project
- another package index, a page of links, or a host whose certificate is not
  checked

The check compares both versions of the file. Moving a line or changing a
login for the same index raises no warning. The report leaves out logins.
For npm the check reads added lines in `package.json`, `package-lock.json`
and `npm-shrinkwrap.json`.

The report names each changed dependency file that this check has no rules for,
such as `go.mod`. If the check cannot read a Python file on either side of
the change, the report says why and cannot say ready to merge. The check
follows local files up to ten levels deep and reads up to 256 files per
requirements file. It reports loops and does not fetch files over the network.

If only a file with another name changes, such as `deps/base.txt`,
the check does not run, even when a requirements file pulls that file in.

## Checking that one user cannot read another user's data

`af ci` opens an object that belongs to one persona as every other persona, and
as a visitor who is not signed in. It fails the check when the object's own text
comes back to somebody who should not have it.

It needs at least one object to open, and two personas that sign in. One persona is
enough when the object belongs to somebody else, such as `owner: {user: "42"}`:

```yaml
security:
  access:
    objects:
      - route: /api/orders/{id}
        id: "1001"
        owner:
          persona: "owner"
        object_class: another user's order
        canary: only-in-order-1001
```

| Field | What to write |
| --- | --- |
| `route` | The address of the object, with `{id}` where its id goes |
| `id` | The id of one object that your seed or your copy really has |
| `owner` | The persona the object belongs to |
| `object_class` | What to call it in the report. Never an id or a value |
| `canary` | A text that is in this object and nowhere else |

The canary is compared on your machine, and the report never repeats it.

When a persona signs in and the manifest has no such object, or when only one
account signs in and every object is its own, the report says under **Normal limits** that access between
users was not tested, and gives the lines to add. It does not change the result.
A project whose personas all have `login: none` does not get that line.

## What the injection checks try

They change one query parameter at a time, on every address with a query parameter
that the run reached. They look for SQL, shell commands, templates, NoSQL operators
and file paths.

SQL injection is found on Postgres, also when the page hides its errors: the check
sends a value that makes the database wait, and measures the answer. On MySQL it is
found only when the page prints the database's error. Other databases are not covered.

These are not tried:

- Values in the body of a request, in a header, or in the path of an address.
- Pages behind a sign-in. The checks send no session.
- Two parameters at once. A page that answers only when two parameters are right may go
  untested.
- NoSQL operators in the name of a parameter, on an address that was asked with another
  method than `GET`. Such an operator matches every record.
- On an address that was asked with another method than `GET` or `HEAD`: a number, a date
  or a uuid in quotes that stands beside another condition with `OR`, as in
  `(id = 'value' OR shared)`. The value that finds it can match every record.

The value `{"$ne":null}` is an operator too, and it is sent with every method. A page
that decodes it on a `DELETE` can match every record of the copy.

A page that excludes a value, as in `NOT (id = value)`, acts on every other record
whatever the value is. The check sends `-1` with every method, so a `DELETE` like that
can remove every record of the copy.

If no address answered any of the attacks, for example because a firewall refused them,
the report says that injection was not tested. One refusal counts as an answer: a `GET`
address that accepts a number, and refuses a harmless word and an attack with the same
status, 400, 404 or 422. It asks for a number, so the attack reached no query. An
application that accepts words and refuses quotes cannot be told from a firewall, and
counts as not tested.

One case is counted wrongly. If a page answers 400 because its database refused the
value, and a firewall in front of it answers attacks with 400 as well, the page counts as
tested although no attack reached it.

If only some addresses refused every attack, the report does not list which ones.

A page can be too slow or too uneven to judge, for example because the machine is busy.
It gets a second look after all the other addresses, and these second looks have two
minutes together. A second look can find a flaw and never clears a page. A page that
still cannot be judged, ended the wait early, or did not answer, is named as not tested,
with its method, such as `GET`. The report says how long its answers took.

The values do not write to the database. A page that saves what it receives still
saves them, in the copy that the run deletes.

## Configuring what a finding does

Put security keys in the `security` map inside `policy`, with the full name of the
rule. Each takes `fail`, `warn` or `ignore`:

```yaml
policy:
  security:
    security.authz.idor: fail
```

A finding at `fail` stops the merge, one at `warn` is reported and the check
still passes, and one at `ignore` is dropped. A level the manifest does not
recognise is refused rather than quietly coerced, the same way every other
policy value is, so a manifest that says `block` is told `block` is not a level
rather than silently warning.

## Exit codes

A security finding that is the worst failure decides the process exit, so a
script reading only the exit knows which kind of problem it hit. A family that
proved the running application is insecure by exercising it exits with the
verification code; a family that refused a change on policy or configuration
grounds, without exercising a runtime hole, exits with the policy denial code.
The catalog carries both, and the rule's own key decides which one applies.

## Reading findings from a coding agent

The `read_security_findings` tool returns the security findings of a stored run,
grouped by family. You can filter them by level and location. Today those are
only the database security findings of a migration rehearsal. The other families
run in `af ci`, and their findings are in its report.

It answers only for the commit you have checked out. When no run looked at that
commit it says `NOT CHECKED`, which is not a pass. It returns the rule, the
level, a title, a fix and the location, and never a value.
