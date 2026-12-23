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

Twelve runners on 64 cores is a little over the four cores GitHub gives a job.
On 32, two pull requests at once starved each other and tests that watch the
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

## The light runners

Some jobs take seconds: the ones that add up the results of others, and the
small checks. Behind the heavy jobs they waited longer than on GitHub's
machines. They decide whether a change may merge, so they also must not share
anything with a job that ran a change's code. `light/` gives them runners of
their own, with the label `af-ci-light`.

A light runner starts a new container for every job and throws it away after it.
The container has no folder, cache or Docker of another job, no privileges, at
most 4 processors and 8 GB of memory, and a network that reaches the internet
but not this machine, its other runners or Azure's identity address. The job
cannot read the key the runner signs in to GitHub with. `light/check-job.sh`
tries each of these, and `light/install.sh` starts nothing when one is possible.

What this does not stop is somebody who can push a branch and sets out to break
out of one of the privileged runners above. That reaches the whole machine.

As root on the machine, with a registration token on stdin:

```sh
./light/install.sh 3
```

It builds nothing and touches no other runner. Then set the repository variable
`AF_CI_LIGHT` to `on`. With any other value these jobs run at GitHub. Turn it
off before `light/remove.sh`, because a job for a label nobody has waits a day.

## Who may run here

Only pull requests from branches of this repository. The `machine` job in
`.github/workflows/ci.yml` sends forks, Dependabot and `main` to GitHub's
machines. A fork brings its own workflow file, though, and can ask for this
machine by name, so every runner here also decides for itself. Before the first
step `job-allowed.sh` reads the event GitHub sent, and `job-started.sh` ends any
job that is not such a pull request. A privileged container is not a wall
against somebody trying to get out of it, so this is the rule that matters, and
it is why nothing that publishes or deploys runs here.

GitHub's runner carries on when that script is missing or broken, so a runner
starts only when `guard-check.sh` has seen it refuse a fork.

The machine's Azure identity can turn this one machine on and off and nothing
else. Jobs cannot reach the address that hands out its token.

### A job is red after two seconds and has no log

That is a refused job, and the machine is not broken. "Set up job" passed, "Set
up runner" looks as if it were still in progress, the steps after it have no
result, and the log says `BlobNotFound`. GitHub cannot show the reason, because
the process that would send it is what was stopped. The job was not a pull
request from a branch of this repository, or Dependabot had a part in it. Give
it `runs-on: ubuntu-latest`.

### What stays open

On the large runners a job that may run here is root in its container, the
runner's own folder is kept between jobs, and the folder with these scripts could
be mounted again for writing. So a job of ours could take this check out
for every runner here, until `install-guard.sh` is run again. A fork's job never
gets that far, and on the light runners no job can.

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

`install.sh` restarts every runner at once and stops their jobs. When only the
scripts that keep forks out or `af-runner@.service` changed, run
`install-guard.sh`, which restarts nothing, and then `roll.sh` where `gh` and
`az` are signed in. It restarts one runner at a time after its job is done, and
stops a runner that does not refuse a fork. Run one `roll.sh` at a time, and
nothing else through `az vm run-command` beside it: Azure takes one command at a
time, and a refused one makes `roll.sh` stop a healthy runner.

Do not use `install.sh` for this, because it restarts all of them under their
jobs. The way back is the unit as it was before, and then a restart of each
runner when it is idle:

```sh
cp /etc/systemd/system/af-runner@.service.before-guard /etc/systemd/system/af-runner@.service
systemctl daemon-reload
systemctl restart af-runner@1
```

Set the repository variable `AF_CI_MACHINE` to anything but `on` to send every
run to GitHub's machines.
