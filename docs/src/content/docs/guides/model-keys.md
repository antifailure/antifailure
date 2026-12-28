---
title: Your own model key
description: Add an Anthropic or OpenAI key for the test agents, check that it works, or use a local model.
sidebar:
  order: 20
---

The agents that test your app use a model to read a page and decide what to do next. You
bring the key. It stays on your machine, and calls go straight to your provider. You do not
need an Antifailure account.

```sh
af model set anthropic   # asks for the key and does not show it
af model test            # one cheap call to check that it works
af model show            # what is set, and where it came from
```

The providers are `anthropic` and `openai`. If you have keys for both, Anthropic is used.

**You can also run with no key.** A built in planner then drives the browser by matching the
words of your workflow. A model copes better with a task written as a sentence. `af doctor`
shows which one you have:

```
ok    Model key    none set, so agents use the built-in planner, with no model
```

## Add a key

```sh
af model set anthropic                       # asks for it
af model set anthropic --stdin < key.txt     # reads one line
af model set anthropic --from-env MY_KEY     # reads that variable
```

There is no `--key` flag, because a key on the command line ends up in your shell history.

The key is stored in your system keyring: the macOS keychain, Secret Service on Linux, or
Credential Manager on Windows. A machine with no keyring uses an encrypted file under
`.antifailure`. That needs a passphrase in `AF_SECRET_PASSPHRASE`, which has no default:

```
AF-SEC-004 The encrypted local secret store has no passphrase. No system
keyring answered and AF_SECRET_PASSPHRASE is not set.
```

The command tells you which one it used.

## Check a key

```
$ af model test

Model
  Asking https://api.anthropic.com for one token as claude-sonnet-5...

  The key works. api.anthropic.com answered as claude-sonnet-5.
  412 ms, fingerprint 8f2c41ad.
```

This makes one real call for a single token. If it fails, it tells you which of these
happened:

| What happened | What to do |
| --- | --- |
| The key is revoked or wrong | Store the right one. |
| The account has no credit | Add credit. The key is valid. |
| The model name does not exist | Set `AF_MODEL` to a model this key can use, or unset it. |
| Rate limited | Wait and run it again. The key works. |
| The provider is down | Try later. This says nothing about the key. |
| Nothing answered | Check that this machine can reach the endpoint. |
| The answer was not a completion | The endpoint does not speak the provider's API. |

`af model show` and `af doctor` then show the date you checked it. A key you have not tested
shows as a warning. A new key has to be tested again.

## Choose a model

```sh
export AF_MODEL=claude-opus-5
```

Without it, the model is `claude-sonnet-5` for Anthropic and `gpt-4.1` for OpenAI.

## Which key is used

Antifailure looks in this order and uses the first key it finds:

1. `ANTHROPIC_API_KEY` or `OPENAI_API_KEY` in your shell.
2. `.env` in the repository.
3. The encrypted file under `.antifailure`.
4. The system keyring, which is where `af model set` normally writes.

An old key in your shell therefore wins over one you just stored. `af model set` warns you:

```
$ af model set anthropic

  Stored the anthropic key in the system keyring.

  It is not the key runs will use. ANTHROPIC_API_KEY is also set
  in this shell's environment, which is asked first.
  Unset it there, or storing this one has no effect.
```

## Use it in CI

Keep the key in your CI's secret store and export it:

```yaml
- run: af test
  env:
    ANTHROPIC_API_KEY: ${{ secrets.ANTHROPIC_API_KEY }}
```

In CI, `af model set` needs `--stdin` or `--from-env`, because there is nobody to ask.

## Use a local model or a gateway

```sh
export ANTHROPIC_BASE_URL=http://127.0.0.1:11434
export OPENAI_BASE_URL=http://127.0.0.1:8080
af model test
```

The endpoint must speak the provider's API:

| Provider | Request | Answer |
| --- | --- | --- |
| `anthropic` | `POST {base}/v1/messages` with an `x-api-key` header | Anthropic's response format |
| `openai` | `POST {base}/v1/chat/completions` with a bearer token | `choices[].message.content` |

Most local servers have an OpenAI compatible mode. Use it with `OPENAI_BASE_URL`. Set the base
address only, without the path. A local model can be slow to load the first time, so try
`af model test --timeout 5m`. The default is 30 seconds.

`af model show` and `af doctor` name a custom endpoint.

## Set a spending limit

A key on your machine has no spending limit. If you have a control plane, you can store the
key there and set a monthly cap:

| | `af model` | [`af provider`](/docs/guides/provider-keys) |
| --- | --- | --- |
| Where the key lives | this machine | the control plane, encrypted |
| Who calls the provider | this machine | the control plane |
| Monthly spending cap | none | checked before each call |
| Needs an account | no | yes |

Runs only use the control plane's key if you point the base URL at it:

```sh
export ANTHROPIC_BASE_URL=https://your-control-plane/byok/anthropic
export ANTHROPIC_API_KEY=<your Antifailure token>
```

**If you have both and do not set this, the local key is used and the cap does not apply.**
`af doctor` warns you:

```
warn  Model key    anthropic/claude-sonnet-5 from the system keyring, not capped
```

## Change or remove a key

Run `af model set` again to replace a key, then `af model test`.

```sh
af model rm anthropic
```

This removes the key from the keyring and from the encrypted file. Set
`AF_SECRET_PASSPHRASE` first, or the file is skipped without a message. It cannot remove one from
your shell or `.env`, and tells you if one is still there.

**Neither command revokes a key.** If a key leaked, revoke it at Anthropic or OpenAI too.

## What is sent to the provider

The model gets the workflow, the steps so far, and what a screen reader would read on the page:

- the page's address and title
- the names of its fields and buttons
- the visible text

A desktop window can also supply text. Phone screens and terminal output stay local, even with a model key.

It does not get screenshots, HTML, cookies, local storage or request bodies. **Visible text is sent**, so it
includes any data the page shows.

Passwords, codes, sign in links and session values of the run are taken out first, and so
are the values in addresses and anything shaped like a known kind of key. The runner also
hides typed text and each line of it, even when the screen wraps the words differently.
Inputs shorter than four characters are hidden only as separate words. They can remain
visible inside a longer word or number.
An application can still display other private data, so use masked data and test accounts.

Your key is sent only to the provider, or to the custom endpoint you set. It is not written to
logs, events or support bundles, and is removed from any output that quotes it. No command
prints a key. `af model show` prints a short fingerprint so you can tell which key it is.

## Network rules do not block it

The agents run on your machine, outside the environment. So `default: block` in your
[network rules](/docs/concepts/egress) does not stop their model calls, and you do not need a
rule for the provider. If your **app** calls a model, that does need a rule.

Related: [user flow tests](/docs/concepts/agents),
[provider keys](/docs/guides/provider-keys), [network rules](/docs/concepts/egress).
