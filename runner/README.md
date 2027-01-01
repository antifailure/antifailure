# Runner

Drives an application the way a person does, and returns a verdict with
evidence.

It reads a job document on standard input and writes results on standard
output, as JSON. A subprocess with a document boundary rather than a library,
because the engine is Go and the browser automation that actually works is
TypeScript; the alternatives are a worse browser driver or a foreign function
interface, and this is neither.

```
echo '{"base_url":"http://127.0.0.1:46000","artifacts":"/tmp/af","workflows":[...],"personas":[...]}' \
  | node --experimental-strip-types src/main.ts
```

## No build step

Node runs the TypeScript directly by stripping the types. That rules out
parameter properties, enums, and namespaces, which cost a few written out
constructors, and it removes an entire toolchain between the source somebody
reads and the code that runs.

## Surfaces

The same workflow model drives more than a browser, because the design is to
drive the ACCESSIBILITY REPRESENTATION rather than selectors. A browser exposes
a tree of roles and names. A terminal's rendered cells are its tree, so a
workflow that reads as a sentence ports from one to the other and only the
driver underneath changes.

The registry in `src/drivers/driver.ts` decides which surfaces this build can
drive, and the table below says the same thing. A test in
`test/drivers.test.ts` compares the two, so the table cannot fall behind it.

| Surface | Status | What drives it |
| --- | --- | --- |
| `web` | built | A browser through its accessibility tree, with Playwright. |
| `terminal` | built | A command line program, through a pipe or a real pseudo terminal. |
| `desktop` | built | Native macOS applications through the accessibility API, and Electron applications through Chromium's tree. |
| `ios` | built | An app on the iOS simulator, through Appium's XCUITest driver. |
| `android` | not built | Written against Appium's UiAutomator2 driver, and not yet driven end to end. |

A terminal workflow that declares a `screen` is given a real pseudo terminal of
that size, sent the bytes a keyboard sends for `<down>`, `<ctrl-c>` and the
rest, and judged against the grid of cells the program drew rather than the
byte stream it wrote, which is the only way a curses program can be judged at
all. One without a screen is driven through a pipe and judged on everything it
printed, and that distinction is not a preference: a pseudo terminal echoes
what is typed into it, so a line oriented program driven through one could have
its expectations met by its own input. The
[terminal guide](https://antifailure.dev/docs/guides/terminal) has the rest.

A native desktop run needs the macOS Accessibility permission, which a person
grants, and a desktop workflow needs a `desktop` block naming the application.
The [desktop guide](https://antifailure.dev/docs/guides/desktop) covers both
kinds. An iOS run needs Xcode and an Appium server with the `xcuitest` driver
installed; when that server is not listening, every iOS workflow is blocked
rather than charged to the application. `examples/mobile-probe` is the app it
was proved against.

Android's code is written and unit tested against the tree UiAutomator2
produces, and no run has driven a real application with it yet. Until one does,
the registry marks it unavailable and a job that names it is refused by name
instead of passing having tested nothing.

The pseudo terminal is `@lydell/node-pty`, whose per platform binaries are
ordinary npm packages rather than a compile step, and the terminal emulator is
`@xterm/headless`, which is pure JavaScript. Both are loaded only when a
workflow actually asks for a screen, so a run with no terminal workflow in it
touches neither.

## What it decides, and what it refuses to decide

Five verdicts, and the distinction that matters is between `fail` and
`blocked`. A browser that crashed, a page that never loaded, a persona with no
password: none of those is evidence about the application, and charging them to
it is how people learn to ignore the results.

A quoted expectation asks for the text itself. Without a key the runner
can match plain labels. Only browser and desktop workflows ask a model. Both readings
must agree and the first must quote visible text. A planner saying it is finished proves nothing by
itself. A check without enough evidence is `unverified`.

## Bring your own key

With `ANTHROPIC_API_KEY` or `OPENAI_API_KEY` set, a model reads the page and
decides what a person would do next. Without one, the deterministic planner
runs and the workflows that depend on reading a page come back `unverified`
rather than guessed at.

The key is yours. Nothing here ships one, the engine never stores one, and the
key is read from the runner's own environment rather than sent in the job
document, so it never passes through a file the engine wrote or a document
anybody logged. `AF_MODEL` pins a model; `ANTHROPIC_BASE_URL` and
`OPENAI_BASE_URL` point at a gateway.

Two properties matter more than the prompt. The model chooses from a fixed set
of actions against names that are actually on the page, so it cannot invent a
button: anything it names that is not there is refused rather than
approximated, because a click on the wrong control produces a result that looks
like an application failure and is not one. And it never sees the page's HTML,
only the accessibility snapshot, which is what a person navigating with a
screen reader gets and keeps whatever is in the DOM out of somebody else's
logs.

A model that cannot be reached mid run falls back to the deterministic planner
rather than ending the workflow, because a model being down is not evidence
about the application.

## Check checkout decisions against the orders API

From the repository root, with Node 24, Go 1.26 and the Postgres server
tools (including pg_config) installed, run as a non-root user:

```sh
sh runner/scripts/checkout/orders.sh
```

This runs six paths twice. Buy one, two or three items at a dollar each.
The payment either succeeds immediately or the bank is unavailable once
and the retry succeeds. The test calls the Go example's customer and order
handlers in memory. It supplies payment replies without contacting a bank.
The labels describe API results, not screens seen in a browser.

The test starts a temporary Postgres server on a private Unix socket,
applies the example migration and clears orders before each path. After
each action, Antifailure runs the database checks from the example's
manifest. The runner also checks that a failed payment saved nothing and
that success saved exactly one order for the right customer and amount.
It compares actions, state changes and the final result on replay.
A mismatch or a database check that cannot run fails the command.

## Replay checkout decisions offline

From the runner directory with Node 24, install dependencies with `npm ci`
and Chromium with `npx playwright install chromium --only-shell`. Then run:

```sh
node scripts/checkout/run.mjs cases artifacts/cases
node scripts/checkout/run.mjs replay artifacts/cases
node scripts/checkout/run.mjs pilot artifacts/pilot checkout-pilot
```

This example runs a local HTML checkout in offline Chromium. Each path gets
a new page and an empty SQLite database. It calls no payment service.
The runner clicks DOM buttons, reads the heading and checks the cart quantity,
payment attempt count and saved orders after each click. This is not a test
of a deployed shop, real payment timing or the `af ci` command.

A shopper buys one, two or three items. Each payment can succeed, come back
late, find the bank unavailable or find the service busy. A late reply only
allows a status check. The last two results allow cancellation or another
attempt. After seven attempts the shopper must cancel if still unsuccessful.
Cancellation completes a path. It should leave no order.

There are 1,524 possible paths under these rules. The optional last argument
is a seed (default `checkout`). The same seed selects the same paths without
replacement. Cases selects 100 and pilot selects 1,000. Use separate folders
for each run. In each folder:

* `paths.json` lists the choices and expected results, including paths not run.
* `case-ID.json` pairs each click with its screen and database checks or
  records why the run stopped.
* `summary.json` counts possible, generated, executed, interrupted and completed
  paths. Executed means started. A failed check ends a completed run and also
  counts as failed. An execution error counts as interrupted, not completed.
  Three interruptions stop the batch.
* Replay reads the first 20 saved paths and runs each five more times without
  drawing new choices. `replays.json` includes each new trace and separate
  comparisons of actions, intermediate results and the final outcome.

Two cases with the default seed:

| ID | Choices and replies | Last screen | Database |
| --- | --- | --- | --- |
| 506 | Buy 1, service busy, retry, late reply, check status | Order confirmed | Two attempts, one order for one item |
| 383 | Buy 1, service busy twice, bank unavailable, cancel | Cancelled | Three attempts, no orders |

A failed check can be replayed too. A repeated failure may match the saved
trace but still returns a nonzero exit code. Each repeat replaces the report
with results so far, including interruptions. A missing trace, interruption
or mismatch also makes the command exit unsuccessfully.

### How many different things did the shopper do?

The summary counts passing cases two ways. Both ignore case IDs, failed
checks and interrupted runs. `distinctClickSequences` counts ordered lists
of buttons actually clicked. `distinctPathsWithReplies` also includes the
simulated reply at each step. For example, a busy service and an unavailable
bank can both lead to **Buy 1, Place order, Cancel**. That is one click
sequence but two paths with replies.

| Sample | Distinct click sequences | Distinct paths with replies |
| --- | ---: | ---: |
| 100 cases, seed `checkout` | 35 | 100 |
| 1,000 cases, seed `checkout-pilot` | 60 | 1,000 |

The 1,524 possible paths also include replies. They are not 1,524 ways
to click through checkout.
