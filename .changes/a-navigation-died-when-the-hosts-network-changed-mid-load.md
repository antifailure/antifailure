# fixed

A page load failed with `net::ERR_NETWORK_CHANGED` when the machine's network
interfaces changed while it was loading.

Chromium raises that error when an interface appears or disappears during a
navigation: a Docker network created by another test on a CI runner, a VPN
connecting, Docker starting on a laptop. The page was fine and a second try
succeeds, but the runner took the first failure as the answer, so a workflow
or a persona check died on a cause that had nothing to do with the application.
The runner now repeats a navigation that failed with that error, and only that
error, up to three more times with a growing pause. Any other failure is
reported at once, and a navigation that keeps failing says how many attempts it
took.
