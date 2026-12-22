# fixed

Every pull request built the control plane image from nothing on the CI
machine, about 77 seconds, with a warm cache saved by `main` a few hours
before. GitHub files a cache under the path it was saved from. Its own machines
work in `/home/runner/work` and ours worked in `/home/runner/actions/_work`, so
the lookup answered "not found" and nothing said why. Ours works in the same
folder now.
