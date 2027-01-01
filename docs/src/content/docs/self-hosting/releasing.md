---
title: How a change ships
description: What happens after a commit lands on main, how a build reaches the installer and the hosted service, how to pin a build, how to roll back, and what to check at each stage.
sidebar:
  order: 6
---

Antifailure has no release step. Nobody tags a version, writes release notes or
moves a pointer by hand. Every commit on `main` that passes the blocking checks
becomes a build, and the newest build is the one the installer hands out. This
page explains that path from the first push to the moment a stranger can
download the change, and what to do when a stage goes red.

[Releases and how to verify one](/docs/security/releases) is the companion page,
written for the person downloading a build rather than the person shipping one.

## The path from a commit to a download

1. **A commit lands on `main`.** That can be a merged pull request or a direct
   push. Nothing else is needed.
2. **CI runs.** `.github/workflows/ci.yml` runs the blocking checks on that
   commit. If any of them fails, the commit is not published.
3. **Publishing starts when CI finishes.** `.github/workflows/publish.yml` runs
   once CI completes green on a push to `main`. Its first job confirms two things
   before it builds: the commit is on `main`, and CI passed on that exact commit.
   A commit that fails either check stops here.
4. **The build is made.** The workflow builds the six platform archives, the
   egress sidecar image, `checksums.txt`, the software bill of materials, the
   third party notices and the signatures. It builds every archive a second time
   and refuses to publish one whose two copies differ. The release is created as
   a draft, its files are uploaded, and it is published as a prerelease. A
   prerelease is invisible to the installer, so nothing points at the build yet.
5. **The build is promoted.** Promotion is the only step that moves the pointer
   the installer reads. It is covered in the next section.
6. **The hosted service deploys on the push**, without waiting for the steps
   above. `.github/workflows/cd.yml` puts the commit straight into production
   and never deploys one older than the commit already live. See
   [Hosted deploys](#hosted-deploys).
7. **The website deploys on every push** to `main`.

### The build id

Every build is named by the commit it was made from:

```text
YYYYMMDD-HHMMSS-<sha7>
```

The date and time are the commit's committer date in UTC, and `sha7` is the
first seven characters of the commit. An example is `20261212-153045-1a2b3c4`.
The git tag for a build is the same string with `build-` in front of it. The ids
sort in the order the builds were made, so the newest build has the largest id.

`af version` prints the id of the build it is. A binary that prints `dev` was
not built by this path.

## How the pointer moves

The installer and `af update` learn the newest build from GitHub's latest
release. A build is promoted to that position only when it is ahead of the
build that holds it now:

- The workflow asks GitHub how the new commit compares with the commit of the
  current latest build. If the new commit is ahead, the build is promoted.
- If the commits are the same, the build is already live and nothing changes.
- If the new commit is behind the current one, a newer build is already live. The
  older build stays published as a prerelease and is not promoted. An older build
  never overwrites a newer one, even when it finishes building later.
- If the commits have diverged, the promotion is refused, because `main` is
  linear and a diverged commit means something is wrong.
- Before it writes, the promotion reads the current latest again and decides
  again if it changed. It tries up to three times.
- Promotions run one at a time, through a shared concurrency group. Two builds
  that finish together cannot both take the pointer.

**A failure before promotion leaves the last good build serving.** A build that
fails its checks, its reproducibility test or its signing never reaches the
pointer. Its draft or prerelease sits in the list, and the installer keeps
handing out the last good build.

### Checking that a build went live

```sh
gh release view --repo antifailure/antifailure --json tagName,isPrerelease \
  --jq '"\(.tagName) prerelease=\(.isPrerelease)"'
```

The `tagName` you see should be the build you just pushed, with
`prerelease=false`. The `promote` job's log in the publish run says what it did
and why, in one line, including the reason it skipped a build that was behind.

When a build is promoted on the live channel, the same job also gives the
control plane images that build. It waits up to 20 minutes for each image's
`main-<sha7>` tag and then adds `latest` and `build-<id>` to that image with a
registry retag, not a rebuild. If a tag never appears, the job fails and names
the image, and the latest release stays the promoted build, so check the
control plane tags before you rely on them.

## Installing a build

The newest build is the default everywhere:

```sh
curl -fsSL https://antifailure.dev/install.sh | sh
```

To pin a build, name its id. Both forms work:

```sh
curl -fsSL https://antifailure.dev/install.sh | AF_VERSION=build-20261212-153045-1a2b3c4 sh
curl -fsSL https://antifailure.dev/install.sh | AF_VERSION=20261212-153045-1a2b3c4 sh
```

`af update` moves an installed binary to the newest build. The GitHub Action
takes the same choice through its `version` input. Leave it empty to use the
newest build, or set it to a build id to pin:

```yaml
- uses: antifailure/antifailure@v1
  with:
    version: build-20261212-153045-1a2b3c4
```

Only the newest three builds and the last one of each of the last seven days stay
available, plus any that is pinned, so a pin to
a build stops working once three newer ones exist. Leave the version empty unless
something needs one exact build.

## Rolling back

To get back to the build before the newest one, find its id first:

```sh
gh release list -R antifailure/antifailure --exclude-pre-releases --limit 5
```

The second row is the build before the newest. Then install that one:

```sh
curl -fsSL https://antifailure.dev/install.sh | AF_VERSION=build-<previous id> sh
```

Replace `<previous id>` with the id from that row. This installs the earlier
build on the machine you run it on. The plain install command and `af update`
still choose the newest build, so a bad build stays the newest until a newer
commit is on `main` and publishes. A fix therefore ships as a new commit, and
the rollback command is how a person gets off the bad build in the meantime.

### Rolling back the hosted service

The hosted control plane rolls back on its own. The deploy creates the new
revision at zero traffic, shifts traffic to it, and then checks the public
address. If that check fails, traffic goes back to the previous revision. The
run still fails, so it shows that a rollback happened.

To put an earlier commit in production by hand, run the `cd` workflow again from
the Actions page with `sha` set to that commit. It goes through the same gates,
including the production checks.

A rollback does not undo a database migration. An older build has to tolerate
the newer schema, so check which migrations landed between the two commits
before you roll back across them.

## Retention and pinning

The workflow keeps the newest three builds and the last one of each of the last
seven days, plus any build that is pinned. A build
is pinned in one of two ways:

- It is the current latest build.
- Its commit has a git tag named `keep/<build id>`.

To keep a build around for good, tag its commit and push the tag:

```sh
git tag "keep/<build id>" <full commit sha>
git push origin "keep/<build id>"
```

Pruning deletes a build's release and its `build-` tag once it is outside the
newest three, is not the last one of a day in the last seven, and is not pinned. Tags that do not start with `build-` are never
touched. The releases numbered `v0.1.0` to `v1.10.0`, from before builds existed,
were removed on 2026-12-22; their git tags remain.

## Hosted deploys

Every push to `main` starts a production deploy at once. It does not wait for
CI, because the pull request already passed the same checks and branch protection
keeps a red one out.

A deploy builds the image, creates the new revision at zero traffic, health
checks it on its own address, shifts traffic, and health checks the public
address. If that last check fails, traffic goes back to the previous revision.

Two slower steps run only when they have work to do, compared with the commit
that is live. The configuration apply runs when the Terraform stack changed, and
refuses any change that is not an environment setting. Migrations run when the
database package changed, before any traffic moves, so a failed one leaves the
previous revision serving. When the live commit cannot be read, or the deploy
before this one failed or was rolled back, both run.

CI still runs on `main` afterwards. If the `control plane` or `enterprise` job
fails on the commit that is live, `.github/workflows/cd-rollback.yml` moves
traffic back to the previous revision and fails, so somebody looks. When another
deploy is already on its way it waits for that one to finish and asks again. It
leaves a commit that a person deployed by hand. It does not undo a migration.
The next push deploys as usual.

### A rollback that does not start

A deploy and a rollback never run at the same time. A deploy that is still
waiting for a GitHub machine counts as running, so a rollback waits behind it.
Look for one:

```sh
gh run list --workflow cd.yml --status queued
gh run view RUN_ID --json jobs --jq '.jobs[] | "\(.name) \(.status)"'
```

If `production` says `queued`, that deploy has not changed anything yet. Cancel
it, and the rollback can start:

```sh
gh run cancel RUN_ID
gh run list --workflow cd-rollback.yml --limit 3
```

If `production` says `in_progress`, let it finish. It is changing production, and
it puts the previous revision back by itself when the public address fails.

The rollback needs a GitHub machine too. When all of them are busy, cancel runs of
pull requests, which can be started again later. If you cannot wait, move the
traffic by hand with
[Upgrade and rollback, the manual path](/docs/self-hosting/azure#upgrade-and-rollback-the-manual-path).
The deploy you cancelled does not come back by itself. The next push to `main`
deploys its commit too, or run `cd` by hand.

The `production` environment must have **no required reviewers rule**. With one,
every deploy waits for a person to approve it. The rule is removed at the
repository's environment settings.

## When a stage goes red

| Where | What it means | What to do |
| --- | --- | --- |
| CI on the commit | The commit is not published | Fix it on `main`. The next green commit publishes |
| `plan` in publish | The commit is not on `main`, or CI did not pass on it | Nothing was built. Check the commit and re-run CI if it was cancelled |
| `build` or `sidecar` | A platform failed to build, or the reproducibility check failed | The build is not promoted and the pointer does not move. Fix the cause and push, or re-run the run if the failure was outside the code |
| `publish` | The release could not be created or uploaded | The pointer does not move. Re-run the run |
| `promote` refuses a diverged commit | The build cannot be placed in the order of `main` | Nothing is promoted. Read the log, then fix the cause on `main` |
| `promote` skips a behind build | A newer build is already live | Expected. The older build stays as a prerelease |
| `cd` before its deploy step | The commit is not on `main`, deploys are on hold, or the image does not build | Nothing deployed. Fix `main` |
| `cd` production, migration | A migration failed | No traffic moved. The previous revision is still serving. Read the job's log before retrying |
| `cd` production, health check | The public address failed after traffic moved | The previous revision was restored. The run still fails, which is correct |
| `cd-rollback` | CI failed on the live commit | Production is back on the previous revision, or the log says why it is not. Fix `main`. If the check was wrong and the commit was fine, run `cd` by hand with its sha |

