# fixed

A job on the CI machine was failed for leaking three databases it had never
made. The job before it on the same runner had been cancelled, and its tests
were still running while the cleanup removed what they had left so far. GitHub's
runner ends what a job started only after the cleanup. The cleanup ends it
first now.
