# fixed

A project that declares only checks, such as a library with unit tests, was told that nothing was verified after every check had passed.

The `Antifailure` check on the pull request read the workflows, the invariants and the findings of a report, and never its checks. A repository that requires that check could not merge. Passing checks now count, and so does a finished inspection of the interface in a project with no workflows.

The same check could be green while the comment said "Could not tell if this is ready to merge". The report now carries its own answer, and the check is never greener than that.

**Some pull requests that could merge before are now held.** This happens when a part of the run has no answer: a workflow was blocked, a workflow passes only sometimes, or a check of ours did not run. Read the section "Could not be checked" in the comment for the reason.

If you accept that your own checks sometimes cannot start, or that an invariant sometimes cannot be asked, say so in `antifailure.yaml`:

```yaml
policy:
  unevaluated: warn
```

The check is then green when nothing else is missing, and its title says that your policy accepts something. `policy.check_failed: warn` does the same for a check that failed.

`af change` said "No check will run" for a project with checks of its own, just before they ran. It now counts them.
