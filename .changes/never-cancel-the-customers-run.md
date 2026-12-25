# fixed

A check that timed out cancelled the customer's whole CI run.

GitHub can cancel a workflow run and not one job of it. When a check timed out, a newer
commit arrived, a pull request closed or somebody asked for an environment to be deleted,
the control plane cancelled the run, with the tests, the build and any deploy that were in
it. A queue of 45 minutes was enough. It now never cancels a run. It waits for the job's
own cleanup and says so.

A check whose run has not started is also no longer red after 45 minutes. While GitHub has
an unfinished run for the pull request, the check stays open and says how long it has
waited, for at most a day.
