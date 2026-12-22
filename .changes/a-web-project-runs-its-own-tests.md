# fixed

In a web project, `af init` found the project's own tests and left them out. It
now writes them into the manifest, so `af ci` runs them beside the workflows.

A check such as `npm test` failed on a fresh CI checkout, because nothing had
installed the project's packages, and the report blamed the change. In CI the
locked packages are now installed first, once. When that does not work, the check
is reported as one that could not run, with the reason.
