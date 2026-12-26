# security

The `antifailure:allow` label now approves one commit. It used to stay valid after a
push, so a fork could be approved for harmless code and then run something else.
After a push, or after the pull request was closed and opened again, remove the
label and add it again. Your workflow has to listen for `labeled`, as the one from
`af init` does.

Adding or removing any other label no longer skips the check. GitHub counts a
skipped job as a success, so such a label could turn a red check green.
