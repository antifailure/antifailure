# changed

- The pull request report opens with ready to merge, not ready, or could not
  tell. Each problem that stops the merge comes next, with how to see it again,
  then one line saying what was and was not checked. Everything else is in one
  folded section, warnings first. A check that did not run is no longer told as
  one that failed, and a run that could not look never reads as a pass.
- The report never says ready to merge while a check that was meant to run has
  no answer. Gaps that a healthy run has, such as no saved baseline, are listed
  and do not change the answer.
- Error text in the report is written as text, so it cannot add markup or
  mention somebody.
- The comment from the Antifailure app has one heading, the report's answer. It
  used to say that every check passed above a report that could not tell.
