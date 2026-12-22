# changed

`af ci` compares a change to code with the commit it is based on, and to do
that it builds a second environment and drives it through every exploration and
workflow. It waited until everything else had finished before starting. On this
repository's own check that was 207 seconds of a 482 second run, spent waiting
for nothing: the two environments share no container, network, database branch,
inbox or egress log.

With eight processors or more the second environment now runs beside the first.
The comparison is the same one, built from the same options. It is finished and
torn down before the database insights and the load phase, so nothing timed
against a threshold is timed beside it. On a smaller machine, or when load runs
during the agents, the order is what it was. The phase table shows it as
`base-twin`, and `base-twin-wait` is the part that did not overlap.
