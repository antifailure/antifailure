# The CI machine

One large Azure VM that runs the heavy CI jobs of pull requests from branches of
this repository. It is off until a pull request needs it, and it turns itself
off after twenty minutes without a job.

## Why each runner is a container

Our jobs bind fixed ports and use fixed container names, so two of them cannot
share one Docker host. Each runner is a privileged container with a Docker
daemon and a network of its own. The jobs run in it unchanged, beside each
other.

| Shared by every runner | Private to one runner |
| --- | --- |
| Go build and module caches, the npm cache, browsers, all in `/mnt/af-ci/cache` | Docker images and containers, ports, `/tmp`, the checkout |

Twelve runners on 32 cores is close to the four cores GitHub gives a job. With
twenty, two pull requests at once starved each other and tests that watch the
clock failed. Installing a browser also used to delete the versions it did not
know, which took one from under a job on another branch, so that is turned off.

Jobs work in `/home/runner/work`, the folder GitHub's machines use. GitHub files
a cache under the path it was saved from, so in any other folder a pull request
cannot find the caches `main` saved.

After each job `job-hook.sh` removes the containers, volumes and networks it
left, and empties `/tmp`. Images and build layers stay for a week.

## Where things live

Everything a job reads and writes is on the machine's local disk, `/mnt`, which
is many times faster than its permanent one. Azure empties that disk whenever
the machine is turned off, so `storage.sh` packs the shared caches onto the
permanent disk first and unpacks them at the next start. Docker images come
back through a copy of Docker Hub kept on the permanent disk, which is filled
from Google's public copy because Docker Hub limits how often one address may
download.

## Who may run here

Only branches of this repository. The `machine` job in `.github/workflows/ci.yml`
sends forks, Dependabot and `main` to GitHub's machines. A privileged container
is not a wall against somebody trying to get out of it, so this is the rule that
matters, and it is why nothing that publishes or deploys runs here.

The machine's Azure identity can turn this one machine on and off and nothing
else. Jobs cannot reach the address that hands out its token.

## Setting it up

On the machine, as root:

```sh
./install.sh 12
gh api -X POST repos/antifailure/antifailure/actions/runners/registration-token \
  --jq .token | ./register.sh 12
./install.sh 12
```

The first run builds the image, the second command registers the runners that
are missing, and the last starts them. Run `install.sh` again after any change
in this directory.

Set the repository variable `AF_CI_MACHINE` to anything but `on` to send every
run to GitHub's machines.
