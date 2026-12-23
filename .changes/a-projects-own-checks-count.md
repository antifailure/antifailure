# fixed

A project that declares only checks, such as a library with unit tests, was told that nothing was verified after every check had passed.

The `Antifailure` check on the pull request read the workflows, the invariants and the findings of a report, and never its checks. A repository that requires that check could not merge. Passing checks now count, and so does a finished inspection of the interface in a project with no workflows.

The same check could be green while the comment said "Could not tell if this is ready to merge", for example when one workflow passed and another part of the run never finished. The report now carries its own answer, and the check is never greener than that. A workflow that passes only sometimes no longer counts as a pass.

When `policy.unevaluated` or `policy.check_failed` accepts a result, the check is green and its title says that your policy accepts something.
