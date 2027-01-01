---
title: Crashes
description: A service that dies or logs a crash while your change is tested is a finding, even when every page still answered.
sidebar:
  order: 24
---

A background worker can die while every page still works. An API can log a crash
and answer 200. `af ci` and `af test` look for both, and you have nothing to turn
on.

It follows every service in the environment while your workflows and checks run,
while load runs and while the security checks run.

## What it finds

| Rule | What happened |
| --- | --- |
| `service.crashed` | A service ended with an exit code other than 0. On Kubernetes, where it is started again, the report says how many times. |
| `service.out_of_memory` | A service was ended because it used more memory than it may. |
| `service.stopped` | A web service or a worker ended with exit code 0, and it was meant to keep running. Or something outside killed it, with exit code 137 or 143, and it did not come back. |
| `service.logged_crash` | A service kept running and logged a crash: a Go or Rust panic, an unhandled exception in Node, Python, Java, .NET, PHP or Ruby, or a line at the level fatal. |
| `service.not_checked` | Nobody could look: a log could not be read or was too big, or a copy of a service was gone before anybody saw how it ended. |

On your own computer each finding shows the line that says why, and the last lines
the service wrote. In CI, and in the pull request comment and both report files
everywhere, it leaves these lines out, and the error of a runtime that could not
be asked. A row of your database can stand in them. Check out the commit and run
`af ci` to see them.

Secrets are removed first, also when a colour code or a line break divides them.
From a private key no line is kept. When the value of a name in your manifest
could not be read, no line of any service is shown, and the finding names it.

Everything else in these lines is shown as the service wrote it. That can be:

- a value that is neither in your manifest nor recognised by its form
- a declared value of fewer than 4 characters, or one that is an ordinary word
  such as `admin`
- a declared value of fewer than 12 characters inside a longer word
- a value marked `required: false` that was there when the environment started
  and was gone, without an error, when the report was written
- an email address, or what stands in a row of the database

An agent that asks with `check_change` gets the rule and the name of the service,
and none of these lines. A crash that happens many times is one finding with a
count.

## What fails the check

A crash that your change brings fails the check. When the environment of the
base branch crashes in the same way, the report says it was already there and
the finding is a warning. The same way means the same service, the same exit
code and the same message. A service that already crashed and now crashes for
another reason fails the check. So does a crash on both sides when your change
edits `antifailure.yaml` or `.env`, or when the service runs a published image: the
base runs with the same ones, and they may be the cause. If the image is not yours,
set `external: true` under its `build`. The history of your checks on the control plane
gives such a new crash a row of its own, apart from the old one. It keeps the
service and not the message, so it says "cannot tell" about where else the new
crash was seen.

Docker sometimes kills a service at its memory limit and does not say that memory
was the reason. The report then has `service.stopped` with exit code 137. When only
one of the two environments has the reason, the finding is a warning, and the report
says that it may be older than your change.

The base branch is not always measured. A change to text, tests or styles has no
second environment, for example. A crash then fails the check, and the report
says that nothing was compared. When the last run of the base branch had a crash
of that service, the report says so, and says that nobody compared the reasons.

A worker that ended with exit code 0 may be meant to finish. It is only a note
when it ended on the base branch too, however it ended there, when the base
branch does not have it, or when there was nothing to compare it with. It fails
the check when the base branch keeps it running.

When a workflow did not finish on the base branch, the base never reached what
came after. A new crash is then a warning, and the report opens with "Could not
tell if this is ready to merge".

The base environment is explored and probed for access like yours, and runs your
workflows. It gets nothing else. A service that ends during your `checks`, the
load or the security checks is a warning, because the base was never driven
through that part.
The same goes for the workflows when load runs beside them. Nobody can say then
whether your change is the reason, so the report opens with "Could not tell if
this is ready to merge". The exit code is 0 in that case, unless
something else fails the check. A crash that is only logged in such a part is a
warning and nothing more.

`policy.service_crash: warn` reports without failing, and `ignore` turns it off.
What nobody could look at follows `policy.unevaluated`, which also fails by
default. With `ignore` the report still names it, in the folded part.

A service that wrote more than 256 MB between two looks was read in part. So was
one whose log could not be read to its end in the minute that all services share
at each look. That is a warning at most, and the report says that nobody could
tell. A crash in the part that was read still counts.

## What it does not count

- A cron service that ends with exit code 0.
- Exit codes 137 and 143 when the service is running again. They mean that
  something outside stopped it. Running out of memory is always counted.
- The word error in ordinary text, or an exception that the application caught
  and logged. A Python traceback by itself is not counted for this reason.

## What it does not see

These can still pass:

- A new crash behind a workflow for a new feature. That workflow fails on the base
  branch, which does not have the feature, so the crash is only a warning.
- A crash that is only logged while load or the security checks run. It is a
  warning.
- Nothing watches the services after the security checks. The interface
  inspection and the declared faults come next, and they stop services on
  purpose. A crash after that is not seen.
- A crash in a log format it does not know.
- A child process that died and was replaced while the service itself kept
  running, unless the service logged it as a crash.
- Lines written before the environment was ready.
- On Kubernetes, restarts before the environment was ready, and the logs of any
  run but the last two. A service that ended again too soon is reported without
  its last lines, and compared with the base branch by its exit code.
- `af test` with `--only` does not do this, because it runs only what you named.

When a log could not be read, the report says which one. Nobody having looked is
never shown as nothing having crashed.

## See also

- [Background workers](/docs/guides/background-workers)
- [Fault injection](/docs/guides/chaos), for services stopped on purpose
