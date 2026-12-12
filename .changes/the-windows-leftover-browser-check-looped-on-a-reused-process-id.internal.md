# changed

The runner's Windows tests no longer fail with a stack overflow when the process table holds a reused process id: the helper that looks for a leftover browser now visits each process once.
