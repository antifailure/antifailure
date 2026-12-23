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

Every request is a new call to the model. Nothing is stored, so the same request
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
