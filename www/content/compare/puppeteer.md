---
title: Antifailure vs Puppeteer
description: Puppeteer is a code library that controls a browser. Antifailure makes a copy of your app, with safe data, and tests each change on it for you.
---

Puppeteer is a free code library from the Chrome team. You write
JavaScript, and it controls a Chrome or Firefox browser. Antifailure is a testing tool.
It makes a temporary copy of your app and its data. It tests your change there and tells
you what broke.

## Side by side

| | Puppeteer | Antifailure |
| --- | --- | --- |
| What you write | Each step, in JavaScript | Tasks in plain English. Many checks need nothing written |
| Where it runs | At any web address your script opens | On a new copy of your app that it makes and deletes |
| Browsers | Chrome and Firefox | Chromium |
| Phones | Can give the browser a phone's screen size | iPhone apps, in the simulator on a Mac |
| Results | You add a test tool, such as Jest | One comment on the pull request in GitHub |
| Video | You turn it on in your script | Recorded for each browser task |
| Database changes | Not in its docs | Shows which ones lock a table or slow a query |
| Price | Free and open source | Free and open source on your own machines |

## Choose Puppeteer if

- You want to control a browser from your own JavaScript.
- You need it for other work than testing.
- You need Firefox.

## Choose Antifailure if

- You want to describe a task in plain English, without a script for each page.
- You want a new copy of the app for each change, deleted afterwards.
- You want to see which database changes lock a table or slow a query.

## Use both

They fit together. [Start a copy of your app](/docs/getting-started/quickstart) with
`af up`. Then run your Puppeteer scripts on the same computer, against the address of the
copy. Antifailure can also run your test command for you, as a
[check](/docs/reference/manifest#checks) that passes or fails.

## Where this comes from

Puppeteer's own pages on [what it does](https://pptr.dev/guides/what-is-puppeteer),
[browsers](https://pptr.dev/supported-browsers),
[phone sizes and video](https://pptr.dev/api/puppeteer.page),
[test tools](https://pptr.dev/examples) and
[common questions](https://pptr.dev/faq), and its
[license](https://github.com/puppeteer/puppeteer/blob/main/LICENSE), checked on
December 28, 2026. "Not in its docs" means that we looked and did not find it. If something here
is wrong or old, [tell us](https://github.com/antifailure/antifailure/issues) and we
will fix it.
