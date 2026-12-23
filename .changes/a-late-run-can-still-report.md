# fixed

A pull request check no longer gives up on a run that is waiting for a machine.
The 45 minutes were counted from the push, so a run that waited longer than that
in GitHub's queue was refused when it started, and the check kept saying that
nothing had reported back. The time now starts again when the run starts, and a
run that starts after the check gave up opens it again.
