# added

A long running command on a terminal now shows what it is doing. Under the
lines `af up`, `af ci`, `af insights` and the other commands that bring an
environment up already print, there is a panel with a small moving picture of
the current step (the golden being branched, migrations running, the network
being sealed, services starting), the steps so far, and the two timers. The
pictures build up for as long as a step runs and do not start over.

It is drawn only on a color terminal at least 64 columns wide. A pipe, a file,
a CI log, `NO_COLOR` and a narrower terminal get the one-line status or
nothing, exactly as before, and the lines a command prints are the same bytes
either way. Set `AF_STAGE=off` to keep the one-line status on a terminal.

`af insights` on a terminal prints a short report: what was rehearsed and how
long it took, each lock with a bar and its duration, and each finding with the
first sentence of its fix. It ends by naming what else is in the full report.
The full report is unchanged and is what `--verbose`, `-o json`, a pipe, a
file and the pull request comment get.
