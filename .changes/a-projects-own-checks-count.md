# fixed

A project that declares only checks, such as a library with unit tests, was told that nothing was verified after every check had passed.

The `Antifailure` check on the pull request read the workflows, the invariants and the findings of a report, and never its checks. A repository that requires that check could not merge. Passing checks now count, and so does a finished inspection of the interface in a project with no workflows. A check that could not start is shown as blocked.
