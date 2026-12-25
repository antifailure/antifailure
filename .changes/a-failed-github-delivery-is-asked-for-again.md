# fixed

A pull request lost its check when one GitHub delivery failed.

GitHub does not send a failed webhook delivery again by itself, and the control
plane relied on the opposite. When the database was away for a moment, a handler
failed, or a deploy ended the process that had the delivery, the pull request got
no check and nothing said so.

The control plane now reads the App's own list of failed deliveries every minute
and asks GitHub for each one that was not handled, up to six times within the
three days GitHub keeps them. One that fails every time is given up on and stays
on the System health page for seven days. An event that arrives late no longer
decides how things are: the control plane asks GitHub for the state of the pull
request, the installation or the run at that moment, so an old "opened" does not
reopen a pull request that was merged since. A late approval of a fork counts only
for the commit it was given for.

When a workflow run ended before its lost check came back, that run is started
again once.
