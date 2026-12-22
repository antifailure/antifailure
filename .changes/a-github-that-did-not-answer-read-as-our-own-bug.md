# fixed

Pressing Start, Ask for one or Sync from GitHub while GitHub could not be
reached said the control plane had broken.

Only a refusal GitHub had actually made was turned into a sentence. A connection
that dropped, and an installation token GitHub would not issue, both arrived as
errors no route recognised, so the person was shown "Something went wrong on the
control plane" and sent to look for a fault that was not there.

An outage now says that GitHub did not answer and to try again. It says nothing
was started only when that is known. When the request had already been sent, the
run may be in the queue with its answer lost, so the message says so and points
at the repository's Actions tab, because asking twice can start two runs. A sync
that loses GitHub part way says that no membership was changed. A refused token
says the GitHub App's settings need looking at and names the two variables. A
rate limit on that token is no longer mistaken for a wrong key, nor one on the
member list for a refusal.

GitHub's raw answer stays off the screen and goes to the control plane's log
with the request id. Both failures are still counted on the operator's failures
page, under names of their own.
