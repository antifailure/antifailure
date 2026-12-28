---
title: Antifailure documentation
description: Test every pull request on a temporary copy of your app. Start here.
---

Antifailure makes a temporary copy of your app for each pull request. The copy has
your services and your Postgres data with personal details masked. Antifailure tests
your change there, reports what broke, and deletes the copy.

It runs on your own machine. You do not need an account.

<div class="af-home-lead not-content">
  <a class="af-home-card" href="/docs/getting-started/quickstart">
    <span class="af-home-card-kicker">Start here</span>
    <span class="af-home-card-title">Quickstart</span>
    <span class="af-home-card-body">Install Antifailure and run your first test. You need Docker.</span>
  </a>
  <a class="af-home-card" href="/docs/getting-started/pull-requests">
    <span class="af-home-card-kicker">Then</span>
    <span class="af-home-card-title">Test every pull request</span>
    <span class="af-home-card-body">Run it in GitHub Actions and get the results as a comment on the pull request.</span>
  </a>
  <a class="af-home-card" href="/docs/getting-started/hosted">
    <span class="af-home-card-kicker">When you need it</span>
    <span class="af-home-card-title">The hosted service</span>
    <span class="af-home-card-body">Share environments and results with your team.</span>
  </a>
</div>

## Install it

```bash
curl -fsSL https://antifailure.dev/install.sh | sh
cd your-project
af setup           # writes antifailure.yaml, starts a copy, runs your tests
```

After that you need two commands. `af test` starts a copy if none is up, tests
your change and says if it is ready to merge. `af down` deletes the copy. If you
are unsure what to do next, run `af start`.

See [install options](/docs/getting-started/install) for Windows and other setups.

## How it works

Read these pages to understand what happens in a run.

<div class="af-home-grid not-content">
  <a class="af-home-row" href="/docs/concepts/goldens">
    <span class="af-home-row-title">Masked copies</span>
    <span class="af-home-row-body">How your database is copied once and shared by every environment.</span>
  </a>
  <a class="af-home-row" href="/docs/concepts/masking">
    <span class="af-home-row-title">Masking</span>
    <span class="af-home-row-body">How personal data is replaced.</span>
  </a>
  <a class="af-home-row" href="/docs/concepts/verification">
    <span class="af-home-row-title">Verification</span>
    <span class="af-home-row-body">How each copy is scanned for personal data before use.</span>
  </a>
  <a class="af-home-row" href="/docs/concepts/egress">
    <span class="af-home-row-title">Network rules</span>
    <span class="af-home-row-body">How to block, mock or allow the APIs your app calls.</span>
  </a>
  <a class="af-home-row" href="/docs/concepts/agents">
    <span class="af-home-row-title">User flow tests</span>
    <span class="af-home-row-body">How agents try tasks in a real browser.</span>
  </a>
  <a class="af-home-row" href="/docs/concepts/journal">
    <span class="af-home-row-title">Cleanup</span>
    <span class="af-home-row-body">How everything is removed, even after a crash.</span>
  </a>
</div>

## Look something up

* [Errors](/docs/reference/errors): every error code and how to fix it.
* [Commands](/docs/reference/cli): every command and option.
* [Settings](/docs/reference/manifest): every key in `antifailure.yaml`.
* [Masking functions](/docs/reference/transforms): every way to replace a value.

The settings page is written by hand. If it disagrees with the generated
[schema page](/docs/reference/schemas/manifest-v1), trust the schema page.

## Give the docs to your coding agent

The docs are also available as plain text.

<div class="af-home-agent not-content">
  <a class="af-home-agent-link" href="/docs/llms-full.txt">
    <span class="af-home-agent-title">The whole documentation, as one file</span>
    <span class="af-home-agent-body">Every page in one text file.</span>
    <code>https://antifailure.dev/docs/llms-full.txt</code>
  </a>
  <a class="af-home-agent-link" href="/llms.txt">
    <span class="af-home-agent-title">A short index</span>
    <span class="af-home-agent-body">What Antifailure is and where to find each page.</span>
    <code>https://antifailure.dev/llms.txt</code>
  </a>
</div>

For one page, add `.md` to its address. This page is [`/docs/index.md`](/docs/index.md).

<style>
  /* The documentation home.
   *
   * This page used to carry `template: splash`, which is Starlight's marketing
   * template and turns the sidebar OFF. The one page a new reader lands on was
   * the only page in the set with no way to see what else exists, and below
   * 800px it had no menu button either, so on a phone it had no navigation at
   * all. It also rendered its `title` frontmatter, the single word
   * "Antifailure", as a display headline that told the reader nothing.
   *
   * Hairlines and space rather than shadowed cards, one accent, and the type
   * scale the rest of the documentation already uses. It has to look like the
   * page after it, not like a landing page bolted to the front. */

  .af-home-lead {
    display: grid;
    gap: 1px;
    margin-block: 2.5rem 3rem;
    background: var(--af-rule);
    border-block: 1px solid var(--af-rule);
  }

  @media (min-width: 60rem) {
    .af-home-lead {
      grid-template-columns: repeat(3, 1fr);
      border: 1px solid var(--af-rule);
    }
  }

  .af-home-card {
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
    padding: 1.25rem 1.25rem 1.4rem;
    background: var(--af-surface);
    text-decoration: none;
    color: inherit;
  }

  .af-home-card:hover {
    background: color-mix(in srgb, var(--af-rule) 30%, var(--af-surface));
  }

  .af-home-card-kicker {
    font-size: 0.6875rem;
    font-weight: 500;
    letter-spacing: 0.1em;
    text-transform: uppercase;
    color: var(--color-gray-new-40);
  }

  .af-home-card-title {
    font-size: 1.125rem;
    font-weight: 500;
    letter-spacing: -0.02em;
    color: var(--af-accent-ink);
  }

  .af-home-card-body {
    font-size: 0.9375rem;
    line-height: 1.6;
    color: var(--color-gray-new-40);
  }

  .af-home-grid {
    display: grid;
    gap: 0;
    margin-block: 1.5rem 2rem;
    border-top: 1px solid var(--af-rule);
  }

  .af-home-row {
    display: grid;
    gap: 0.15rem 1.5rem;
    padding: 0.9rem 0;
    border-bottom: 1px solid var(--af-rule);
    text-decoration: none;
    color: inherit;
  }

  @media (min-width: 40rem) {
    .af-home-row {
      grid-template-columns: 11rem 1fr;
      align-items: baseline;
    }
  }

  .af-home-row-title {
    font-weight: 500;
    color: var(--af-accent-ink);
  }

  .af-home-row-body {
    font-size: 0.9375rem;
    line-height: 1.6;
    color: var(--color-gray-new-40);
  }

  .af-home-agent {
    display: grid;
    gap: 1rem;
    margin-block: 1.5rem 2rem;
  }

  @media (min-width: 50rem) {
    .af-home-agent {
      grid-template-columns: repeat(2, 1fr);
    }
  }

  .af-home-agent-link {
    display: flex;
    flex-direction: column;
    gap: 0.4rem;
    padding: 1.1rem 1.25rem;
    border: 1px solid var(--af-rule);
    border-radius: var(--af-radius-md);
    text-decoration: none;
    color: inherit;
  }

  .af-home-agent-link:hover {
    border-color: var(--color-gray-new-60);
  }

  .af-home-agent-title {
    font-weight: 500;
    color: var(--af-accent-ink);
  }

  .af-home-agent-body {
    font-size: 0.9375rem;
    line-height: 1.6;
    color: var(--color-gray-new-40);
  }

  .af-home-agent-link code {
    font-family: var(--sl-font-mono);
    font-size: 0.8125rem;
    color: var(--color-gray-new-40);
    overflow-wrap: anywhere;
  }

  .af-home-agent-body code {
    font-size: 0.875em;
  }

  /* Every interactive row here is a link and the ring has to be visible on a
   * white ground, so it is the same neon ring the rest of the site uses rather
   * than each row's own colour. */
  .af-home-card:focus-visible,
  .af-home-row:focus-visible,
  .af-home-agent-link:focus-visible {
    outline: 2px solid var(--color-neon);
    outline-offset: 2px;
  }
</style>
