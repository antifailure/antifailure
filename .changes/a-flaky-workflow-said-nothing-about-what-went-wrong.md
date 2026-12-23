# fixed

A flaky workflow said nothing about what went wrong, and its trace was from the
attempt that worked.

A workflow that failed and then passed on its retry was reported as flaky with
the sentence "Something is wrong, and it is not reliable enough to call either
way" and a cause of `succeeded`. What the failing attempt saw was dropped before
it reached `af test`, `af ci` or the pull request comment. Its steps to
reproduce, and the trace, screenshot and video beside them, were the passing
attempt's. A flaky result now names the attempt that failed and quotes what it
saw, its cause is that attempt's cause, and its steps and evidence are that
attempt's. The quoted text goes through the same redaction as any other failure
detail.
