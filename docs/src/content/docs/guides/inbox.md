---
title: The inbox
description: Mail an environment sends goes here, so a flow finishes and no real address receives anything.
sidebar:
  order: 5
---

A host in `capture` mode is answered locally. The provider's API returns what it
would have returned, the application carries on believing the message was sent,
and the message lands in the inbox.

```yaml
egress:
  rules:
    - host: api.resend.com
      mode: capture
      note: "mail goes to the inbox; no real address receives anything"
```

That is what makes a sign-up flow finish. A welcome email that never arrives
means an agent waiting for a confirmation link waits forever, and a real email
means somebody's actual address received mail from a pull request.

## Reading it

```sh
af inbox list
af inbox get <id>
af inbox wait --to owner@example.test --subject "Verify"
```

`af inbox wait` is the one to use in a script. It checks what has already
arrived before it starts waiting, which matters more than it sounds: the message
is usually sent before anything starts waiting for it, and a wait that only
looks forward is how a test passes on a slow machine and fails on a fast one.

```sh
af inbox wait --to owner@example.test --subject Verify --timeout 90s
```

With `--reveal` it prints the message, so a script can pull a code or a link out
of it with whatever it already uses for that.

Values are hidden by default. Text output from `af inbox list`, `af inbox get`
and `af inbox wait` never prints a code, a link or a message body; it says that
one is there, and JSON output keeps each field with its value replaced by
`[redacted]`. Add `--reveal` to print them. A script that needs the value should
use `-o json --reveal`, and keep that output out of logs.

## Nothing arrived

```
AF-NET-011 No message matching to=owner@example.test within 60s.
  Next: Check the egress rules; a host in block mode sends nothing, and a host
  with no rule at all is blocked by default.
```

In order of how often it is the cause:

1. The provider host has no rule, so it is blocked and nothing was sent. `af
   net log` shows the refused request.
2. The rule is `block` rather than `capture`.
3. The application sent to a different address than the one being waited for.
   `af inbox list` shows everything captured, which settles it immediately.
4. The send genuinely failed inside the application. `af logs <service>`.

## What is captured

The HTTP APIs of the common providers. Mail sent over SMTP is refused and does
not reach the inbox, so use the provider's HTTP API in the environment.

A provider whose API is not recognized is captured when a rule names its host
exactly. A pattern such as `*.example.com` is not enough, and the request is
refused. The captured request is answered with a plausible success, and
`af inbox get --reveal` shows the raw body.

Related: [egress](/docs/concepts/egress), [personas](/docs/guides/personas),
[workflows](/docs/guides/workflows).
