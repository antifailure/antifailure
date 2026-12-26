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
repository at a time.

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
branch, with the `run_id` input in it. If the file is older, copy the current
[github-workflow.yml](https://github.com/antifailure/antifailure/blob/main/examples/github-workflow.yml).

The timer follows the clock of its time zone. When summer time skips the hour you
chose, the run starts one hour later that day. When an hour comes twice, the run
starts the first time.

If Antifailure is down at that time, the run starts when it is back. After six
hours it does not start, and you get a message that says so.

## Choose who is told

| Where | What you enter |
| --- | --- |
| Slack | The address of a Slack [incoming webhook](https://docs.slack.dev/messaging/sending-messages-using-incoming-webhooks/) |
| A webhook | Any public `https://` address |
| Mail | A member of your organization |

Each one hears about one branch, the default branch unless you name another. It
hears about every run of your workflows on that branch, wherever it was started.

The address is encrypted when you save it, and nobody can read it back. The page
shows its host and its last four characters. Press **Send a test** to see a
message arrive.

An organization can have 50 timers and 50 addresses, and a repository 10 addresses.

## When a message is sent

You get one message when:

- a workflow or an invariant starts to fail
- it passes again
- a run of the timer did not start, never reported, stopped early, or finished
  without an answer for every workflow

The same failure the next day sends nothing. A workflow that was blocked, that
could not be judged, or that passed only on a second try sends nothing either, and
it does not count as good again.

If something in the newest run already fails when you add an address, that address
is told once.

The result of a pull request is on the pull request. It sends no message unless you
name its branch.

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
    { "kind": "workflow", "name": "checkout", "detail": null, "since": "2026-12-22T01:40:52.000Z" }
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
| `still_failing` | What it was told about before and is still broken |
| `good_again` | What it was told about before and passes now |
| `kind` | `workflow`, `rule` for an invariant, or `run` for a run of the timer as a whole |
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
minutes. It gives up on a message after a day. Messages arrive in the order they
were written, so later ones wait for the first.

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
