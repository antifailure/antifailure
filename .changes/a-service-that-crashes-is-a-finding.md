# added

A service that dies while a change is tested is now a finding, and so is one
that logs a crash and carries on. Until now a worker could exit with code 1
during the run, or an API could log a panic and answer 200, and `af ci` said
that the check passed.

`af ci` follows every service while the workflows, checks, load and security
checks run. It reports an exit code other than 0, running out of memory, a
service that stopped although it was meant to keep running, a restart on
Kubernetes, and a panic, an unhandled exception or a fatal line in a log. A
crash the base branch has as well is a warning, and one with another exit code or
message is a new crash. There is nothing to turn on.
`policy.service_crash` takes `ignore`, `warn` or `fail`, and defaults to `fail`.
