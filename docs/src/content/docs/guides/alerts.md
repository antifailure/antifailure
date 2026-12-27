---
title: Timer and alerts
description: Run your checks at a set time, and be told when one starts to fail and when it is good again.
sidebar:
  order: 33
---

A pull request runs your checks when the code changes. A timer runs them once a
day, so you also find what broke without a change: an expired test key, a page
that depends on the date, or a new version of a service you use.

Both are off until you turn them on. An owner or an admin sets them on the
**Alerts** page of [the console](https://app.antifailure.dev/alerts), for one
repository at a time. The page shows its forms to those two roles only. With a custom
role you can make the same changes through the API. That needs `organization.settings`,
and for the timer also `agents.run` for that repository.

## Turn on the timer

1. Choose a time and a time zone.
2. Name the workflows to run, or leave the field empty to run all of them.
3. Press **Turn on**.

At that time Antifailure asks GitHub to run your workflow file on the default
branch. The job brings up an environment, runs the workflows and
[invariants](/docs/guides/invariants), reports, and removes the environment. It
runs in your own GitHub Actions and uses your minutes. It counts toward the
environment limits of your plan.

Your repository needs the workflow file that `af init` writes, on the default
branch, with the `run_id` input in it and the permission `id-token: write`. If the file is older, copy the current
[github-workflow.yml](https://github.com/antifailure/antifailure/blob/main/examples/github-workflow.yml).

The timer follows the clock of its time zone. When summer time skips the hour you
chose, the run starts one hour later that day. When an hour comes twice, the run
starts the first time.

If Antifailure is down at that time, the run starts when it is back. After six
hours it does not start, and you get a message that says so. After several days you
get one message, not one for each day.

The timer starts its runs for the person who saved it last. When that person leaves
the organization or may no longer start agent runs, it starts nothing, and you get a
message. Somebody who may start them saves the timer again.

## Choose who is told

| Where | What you enter |
| --- | --- |
| Slack | The address of a Slack [incoming webhook](https://docs.slack.dev/messaging/sending-messages-using-incoming-webhooks/) |
| A webhook | Any public `https://` address |
| Mail | A member of your organization |

Each one hears about one branch, the default branch unless you name another. It
hears about every run of your workflows that GitHub Actions started on that branch.

The address is encrypted when you save it, and nobody can read it back. The page
shows its host and its last four characters. Press **Send a test** to see a
message arrive.

An organization can have 50 timers and 50 addresses, and a repository 10 addresses.

## When a message is sent

You get one message when:

- a workflow or an invariant starts to fail
- it passes again
- a run of the timer did not start, never reported, stopped early, or left a
  workflow or a data check without an answer

A missing answer is not told when something else in the same run failed or was flaky,
because the run then counts as failed or flaky. Once it was told, only a run that passes
makes it good again.

The same failure the next day sends nothing. In a run that the timer did not start, a
workflow that was blocked or could not be judged sends nothing either. One that passed
only on a second try never does. None of these counts as good again.

When a repository has more than one `antifailure.yaml`, each project has its own
results, by its `name`. A pass in one does not clear a failure in the other.

If something in the newest run already fails when you add an address, that address
is told once.

Only runs of the branch itself count: the timer's, and those that a push, a schedule or
a person started on that branch in GitHub Actions. We take that from the identity GitHub
signs for the job, so the job needs `id-token: write` and must not set
`AF_CONTROL_PLANE_TOKEN`. A pull request never sends a message, also when it comes from
a fork whose branch has the same name. Its result is on the pull request. A job that
checks out another commit than the one it was started for does not count either. This
is so for a run of the timer too, and its message says that no job reported. A run on
somebody's own machine sends none either.

## What a message contains

Names and times. It holds no text from your pages, no data from your database and
no error from your app. Open the link to see those.

A plain webhook gets this JSON in a `POST`:

```json
{
  "id": "8f14e45f...",
  "created_at": "2026-12-22T01:41:07.000Z",
  "type": "checks.changed",
  "repository": "acme/storefront",
  "branch": "main",
  "started_failing": [
    { "kind": "workflow", "project": null, "name": "checkout", "detail": null, "since": "2026-12-22T01:40:52.000Z" }
  ],
  "still_failing": [],
  "good_again": [],
  "url": "https://app.antifailure.dev/runs"
}
```

| Field | Meaning |
| --- | --- |
| `id` | A UUID, the same on every try of one message. Use it to drop a second copy |
| `type` | `checks.changed`, or `test` from the **Send a test** button |
| `started_failing` | What this address is told about for the first time |
| `still_failing` | What it was told about before and has not passed since |
| `good_again` | What it was told about before and passes now |
| `kind` | `workflow`, `rule` for an invariant, or `run` for a run of the timer as a whole |
| `project` | The `name` of the project a workflow is of, when a repository has more than one. Otherwise `null` |
| `name` | The name in `antifailure.yaml`. `null` for a `run` |
| `detail` | What went wrong with a `run`, in one sentence. `null` for the others |
| `since` | When it began to fail |

Slack and mail say the same in words.

## Check the signature

When you add a webhook, the page shows a signing secret once. Every request has a
header made with it:

```text
Antifailure-Signature: t=1797906600,v1=3cea58761801faa1...
```

`v1` is the HMAC-SHA256 of the time, a dot and the body, in hexadecimal:

```js
import { createHmac, timingSafeEqual } from 'node:crypto'

export function isFromAntifailure(secret, header, body) {
  const [, t, v1] = /^t=(\d+),v1=([0-9a-f]{64})$/.exec(header) ?? []
  if (!t || Math.abs(Date.now() / 1000 - Number(t)) > 300) return false
  const want = createHmac('sha256', secret).update(`${t}.${body}`).digest()
  return timingSafeEqual(want, Buffer.from(v1, 'hex'))
}
```

Use the body as it arrived, before you parse it.

## When your receiver is down

Answer with any status from 200 to 299 within ten seconds. For anything else
Antifailure tries again after 30 seconds, then less and less often, up to every 30
minutes. It gives up on a message after a day. A check from that message that goes on
failing is then listed under `still_failing` in the next one, although nobody was told
before. Messages arrive in the order they were written, so later ones wait for the
first.

A message can arrive twice when a server of ours stops just after sending it. Both
have the same `id`.

Nothing starts and nothing is sent while your organization is suspended. The settings
stay, and a message that was waiting goes when the suspension ends. When you delete
your organization, its timers and addresses are removed together with its keys.

Antifailure sends only to public addresses. It refuses an address inside a private
network, also when a public name points at one. It does not follow a redirect.

## Self-hosted

- Slack and webhooks need `AF_PROVIDER_KEY_SECRET`, which encrypts the address.
- Mail needs `AF_MAIL_FROM` and its key. See
  [running it in production](/docs/self-hosting/production).
- The timer needs your own GitHub App with permission to write Actions.
