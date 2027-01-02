# Terminal regression examples

From `runner/`, run `node --experimental-strip-types --test test/terminal_regressions.test.ts` on Linux
with Node 22.6 or later, Python 3 at `/usr/bin/python3`, and Bubblewrap at
`/usr/bin/bwrap`. Bubblewrap must be able to create private namespaces.
Missing tools skip the tests. A failed sandbox launch never runs the example
directly.

Each check runs twice with the same inputs: once with a working example,
then with one fault enabled. The runner must pass the first and fail the
second. There are 39 parcel commands, 15 seating prompts and 21 board
interactions. Only these fixed examples run. Server replies are simulated
in memory. Each run gets an empty home, not the user's files.

These tests do not discover commands or answer unfamiliar prompts. They
check the outcome of a written workflow, not whether the old inspector
would name the fault correctly. The test helper reports raw terminal bytes,
stream names and exit codes that the rendered screen alone cannot show.
The repeated end-of-input prompt stops after 32 tries.

The isolation checks cover a read-only sample, a hidden host path, child
processes, separate network and process namespaces, a cleared environment,
fresh scratch space and a missing sandbox. They test Bubblewrap, not the
old Landlock and seccomp rules. They do not verify restrictions on socket
operations, io_uring, signals or session creation. A separate network
namespace does not mean every socket operation is forbidden.
