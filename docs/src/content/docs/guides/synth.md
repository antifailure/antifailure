---
title: Synthesis
description: Answering an API with a model, when a fixture would have to be invented anyway.
sidebar:
  order: 15
---

`synth` answers a request with a model, given the API's shape and the request
that was made. It is for the case where there is no sandbox, no fixture, and
writing one by hand means inventing content anyway.

```yaml
egress:
  rules:
    - host: api.enrichment.example
      mode: synth
      note: "no sandbox; responses are shaped like the real ones, not real"
```

## What the model is told

The form of the request, and none of its values:

```
POST https://api.enrichment.example/v1/orgs/[hidden-1]/people
{"email": "[hidden-2]", "team_ids": ["[hidden-3]", "[hidden-4]"]}

[hidden-1] text, one word
[hidden-2] text, a mail address
[hidden-3] number
[hidden-4] number
```

- **Names.** The name of a field, or a word in the path, is sent only when your
  code writes the same name. Any other name is hidden like a value, because a
  name can be a customer's: `/orgs/acme` is sent as `/orgs/[hidden-1]`. Tests,
  comments, texts on pages and data files do not count as code.
- **Values.** Hidden, with ten exceptions that decide what an answer looks like:
  `action`, `method`, `operation`, `fields`, `include`, `expand`, `format`,
  `version`, `object` and `type`. Their value is sent when your code writes the
  same value in the same letters.
- **Secrets and personas.** A secret that Antifailure knows is never sent, and
  neither is the name of a persona, even when your code has the same word.
- **Files that are left out.** A file that is generated, or that has more than
  about 1,000 names, gives no names, because it can be a list of people. The
  report names it.
- **The host** is sent as your manifest writes it. A rule for `*.example.com`
  hides the customer's part. A rule for `acme.example.com` does not. With
  `default: synth` no rule names the host. Then each part of it is hidden that
  your code does not use as a name, so the model may not know which service it is.
- **Headers** are never sent.
- A body that cannot be read is named by its type and size. A file is named by
  its type.

A customer who is called like a name in your code is not hidden, and neither is
one in those ten fields whose name stands in a list in your code. This protects
against accidents. It does not stop an application that wants to send its data
to the model.

## What comes back

Where the model repeats a hidden value, your application gets its own value back.
A value that looks like a secret, or that stands in a field named like one,
stays hidden.

The rest is made up, and it is cleaned before your application sees it:

- An address leads to the host your application called, or to `example.test`,
  where nothing answers. In a field such as `next` it becomes empty, so that your
  application stops there. If your rules allow some paths of that host, your
  application can follow such an address to the real service.
- Tags and script addresses are taken out of texts.
- The status is 200 to 299 or 400 to 599. The model cannot send headers.

A request in XML gets its answer in XML. An answer that is too large or cannot
be read becomes a 502. One environment makes at most 200 calls to the model.
After that your application gets a 502 and the report says so.

## When it is the right answer

An API whose responses are descriptive rather than transactional: enrichment,
classification, summarisation, recommendation. Your application reads the shape
and does something with the content, and the content does not need to be
correct for the flow to be exercised.

## When it is not

Anything transactional. Payments, authentication, anything with an identifier
your application will use later. A synthesised charge id is a charge id that
does not exist, and the failure arrives one step further along where it is
harder to read.

Use [`mock`](/docs/guides/mocking) for those, or a real sandbox.

## Determinism

Every request is a new call to the model. No answer is stored, so the same request
can get a different answer the next time, even in the same environment. Use a
fixture when a test depends on the answer.

## When it produces nothing usable

```
AF-NET-030 The AI model did not return a usable response for GET
/v1/enrich?domain=example.com.
  Next: Write a mock response for this endpoint. SYNTH answers are made up
        by a model, so do not rely on them as a pass.
```

Usually a response shape the model could not infer from the request alone.
A fixture for that one path fixes it, and the rest of the host can stay in
`synth`: rules can be narrowed by `paths`.

## The model key

Passed to the sidecar as an environment variable rather than written to a file,
so it never lands on disk inside an environment. It is resolved from the same
chain as every other secret.

Synthesis is off unless a rule asks for it. An environment that quietly called
a model for every unmatched request would be a surprising bill.

Related: [egress](/docs/concepts/egress), [mocking](/docs/guides/mocking).
