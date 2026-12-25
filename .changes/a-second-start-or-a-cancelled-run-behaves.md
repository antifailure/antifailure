# fixed

On Kubernetes, a second `af up` runs its own migration; it reported the first one's
result as its own. An environment started beside another one keeps its sign-in links to
itself. A cancelled `af up` stops waiting for the seed command, and a cancelled fault run
gives the disk space back. Two commands started after a killed run can no longer both
take the branch lock, `af up` after an interrupted migration no longer fails on a
container's name, and a command no longer dies with "send on closed channel". A value of
the wrong type in `antifailure.yaml` is reported with its key and what that key takes.
