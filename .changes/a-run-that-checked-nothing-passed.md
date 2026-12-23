# changed

A pull request from a fork without the `antifailure:allow` label is now red
until a maintainer adds the label. It used to be green with a report saying
nothing ran, so a repository that requires this check could merge it untested.

`af ci` now exits `9`, the code for a run that verified nothing, when:

- a fork's pull request still needs the label, which the report names first
- the pull request event could not be read
- the repository has no `antifailure.yaml` and one could not be drafted, where
  the report says to run `af init`

The action now runs `af ci` on every pull request. It used to skip it, and stay
green, when no manifest could be loaded or the manifest declares only checks.

A change to plain prose alone, such as the README, starts no environment when no
check and no service can read the file and the pull request is into the default
branch. A
change to tests, CI files, images or `.txt` files alone now runs the full check.
The report on a prose change says
that it is ready to merge and why nothing ran, and with a control plane the
`Antifailure` check passes. That check used to say that nothing was verified, so
a repository that requires it could not merge such a change.

To choose otherwise, set `github.fork_policy` on the base branch. `always`
checks every fork without asking, so use it only where you trust every
contributor. `never` does not check forks and leaves the job green, as before:
nothing in such a pull request was tested, and the check does not protect you
from it.
