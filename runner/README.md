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

To run the checks again, send the original job. A saved report contains
results, not instructions. The runner rejects it with exit code 2, even
if you add an output directory. The separate `af replay` command takes
a saved agent scenario, not a runner report.

## Browser goals and required results

For `goals`, a `pass` with cause `explored` means the browser finished exploring.
`reached` says whether page text matched the goal at any point. It does not
prove an action produced the right result. To require a receipt, put an
expectation such as `"expect": ["\"Total: 18\""]` on a workflow instead.

## Independent opening choices

Restarting the client does not undo orders or other writes. When a workflow
uses `alternative_controls` or `nested_controls`, the engine must confirm either no service
(`choiceService: "none"`) or a supported copy. Missing information blocks
the check. A single choice without branches needs no adapter.

For one disposable local Go service with all state in a synthetic file, use
`engine/pkg/choicecopy.File` as the HTTP handler. Pass the initial bytes,
a private scratch directory, the ordinary handler, and a handler that reads
and writes only the supplied copy. Set `database.provider: none` and declare
`{name: AF_CHOICE_COPIES, value: local-v1}` in that web service's `env`.
Do not share the instance with other clients or use background writers.
Every choice, including the first, gets a new file. The runner compares the
starting and ending fingerprints on replay. It never sends the file contents
to the report or deletes a copy. If interrupted, discard the disposable
instance rather than reusing it.

`File` records changes for replay but does not know which write is right.
To check the saved result even on the first run, use `choicecopy.CheckedFile`
with one more argument. For a file containing just the selected label:

```go
func(want choicecopy.Choice, saved []byte) (bool, error) {
    return want.Is(string(saved)), nil
}
```

For structured data, parse the file and check the intended fields. Return
`false, nil` for a wrong order or an error for unreadable evidence. The former
fails the choice; the latter blocks the run. The file and error text stay in
the service.

### Two choices with PostgreSQL

For two opening choices on one local service, set `database.provider: docker`
and `AF_CHOICE_COPIES=postgres-v1` in the service environment. Use only a
disposable cluster with one primary store, no source URL and no other writers.
This is an explicit service adapter, not automatic isolation for existing apps.

Prepare an idle `af_choice_seed` database with small synthetic tables. For
`choicecopy.Postgres.Handler()` inside the local service, parse the injected
`DATABASE_URL` with pgx and change only `cfg.Database` to `"postgres"` for
`Admin`. The branch is at `db:5432` inside Docker, not the host loopback.
A host-side fixture can use `127.0.0.1`. Both need CREATEDB and no fallback
hosts. Each choice gets a new database cloned from that seed.
Serve requests only through the connection
provided to `Serve`. Have `Snapshot` read the relevant rows in a stable order
and `Check` compare those bytes with the approved choice as above.
The adapter reads committed rows on a new connection before dropping the copy.
Missing proof blocks the check; a file receipt is not enough. Discard the
whole cluster after the job, even on interruption.

### A second terminal menu

A terminal runner job can name one opening option that leads to another
menu. Use nested_controls in a terminal manifest. For example, use
these fields together in one terminal workflow with a screen and an
expectation, without scripted input or `followControls`:

```json
{
  "control": "Delivery",
  "alternativeControls": ["Pickup"],
  "nestedControls": { "Delivery": ["Standard", "Express"] }
}
```

This checks Delivery then Standard, Delivery then Express, and Pickup.
Each path starts fresh under the same service rules and time limit.
At most eight paths are allowed. Each menu must show every approved option
exactly once with a unique key. The runner never types a saved key.
Read `controlLeaves` for each path and its status. Replay stops at the first
difference (`changed`); remaining paths are `not-run`, not passes.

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
| `android` | built | Written tests on an Android emulator through Appium's UiAutomator2 driver. |

A terminal workflow that declares a `screen` is given a real pseudo terminal of
that size, sent the bytes a keyboard sends for `<down>`, `<ctrl-c>` and the
rest, and judged against the grid of cells the program drew rather than the
byte stream it wrote, which is the only way a curses program can be judged at
all. One without a screen is driven through a pipe and judged on everything it
printed, and that distinction is not a preference: a pseudo terminal echoes
what is typed into it, so a line oriented program driven through one could have
its expectations met by its own input. The
[terminal guide](https://antifailure.dev/docs/guides/terminal) has the rest.

Set `AF_TRY_PROGRAMS=1` in the environment running `af test` to explore
terminal workflows locally. No other value turns it on. A program that
prints the expected text but exits unsuccessfully now fails the check.
After the written steps pass on a quiet, still open screen, the runner
also changes its width to 40 columns (80 if already that narrow) and
watches for an unsuccessful exit for 600 ms. It skips the resize when
watching for forbidden text or when there is not enough time left.
It sends no extra keys and never runs the command a second time.

In this mode the runner keeps terminal text in memory only. Live viewers
and reports get workflow names, status, timing and fixed explanations,
not commands, input, screen contents, output or reproduction steps.
This does not restrict what the tested program itself can write or send.
Without this option, normal terminal steps and reports are unchanged.

A native desktop run needs the macOS Accessibility permission, which a person
grants, and a desktop workflow needs a `desktop` block naming the application.
The [desktop guide](https://antifailure.dev/docs/guides/desktop) covers both
kinds. An iOS run needs Xcode and an Appium server with the `xcuitest` driver
installed; when that server is not listening, every iOS workflow is blocked
rather than charged to the application. `examples/mobile-probe` is the app it
was proved against.

For Android, use a disposable emulator with the Android SDK and Appium's
UiAutomator2 driver. [Run the Android shop checks](../examples/mobile-probe/README.md#check-the-android-shop-on-an-emulator)
to compare the results with web. This tests written workflows, not automatic discovery.
The driver checks Android's system crash events since launch, so a crash counts
even if the app reopens. It checks locally and reports the crash without copying
the event text.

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

## Compare a platform with web

From `runner/`, run the web checks with Node 22.18 or later. No model key is needed.

```sh
npm ci
npx playwright install chromium --only-shell
node --test test/web-baseline.test.ts
node --test --test-name-pattern='explores a real application' test/browser.test.ts
```

The first test file drives a local shop in Chromium. Each action has a working
and a broken version. The button and the expected text stay the same. The shop
changes only what it shows after submission. These are screen checks, not proof
that an order was saved in a database.

| What to check | Written web tests | Automatic web discovery |
| --- | --- | --- |
| Find actions | Find the named button and submit the form. | Find the upgrade button and links without a script. |
| Try alternatives | Only the named action is tested. | Try another route to the paid plan when the button does nothing. |
| Detect a problem | Fail when the exact expected text is missing. | Report a button that does nothing and a link without a name. Discovery cannot know the correct order count. |
| Explain it | Give the action and missing text, with a screenshot and trace. | Name the page and control. Report findings separately from the verdict. |
| Replay it | Run the same written check again from a fresh page. | Repeat with the same seed and compare actions, pages and findings. |

### Checklist for another platform

1. Use the actions and results in [platform-cases.ts](test/platform-cases.ts).
   Start each case fresh. Drive the real app and confirm it received the action.
2. Run all ten cases in each of the three rounds, without retries. Give each
   test its round and case name. Use `checkOutcome` and keep the test output:
   a broken case that passes is a miss, a working case that fails is a false
   alarm. Count incomplete checks separately. A correct run has 15 passes and
   15 expected failures. For terminal apps, repeat the ten once at a wider size.
3. Remove one dependency for a separate run. Use `checkSetup` to verify the
   report names the missing tool and says the check was blocked, not failed.
   The web test points Playwright at an empty browser folder.
4. Record each row above separately for written tests and automatic discovery.
   Mark anything not demonstrated as untested. A passing written test does not
   prove that discovery can find the same bug.

### Electron window checks

From the runner directory, point `AF_ELECTRON_BINARY` at the Electron executable,
not the npm launcher. On Linux use a display or put `xvfb-run -a` before `node`.

```sh
AF_ELECTRON_BINARY=/path/to/electron AF_REQUIRE_DESKTOP=1 \
  node --test --test-name-pattern='Electron discovery|Electron shop|desktop run reaches' test/desktop.test.ts test/main.test.ts
```

Each case opens the same local shop as the web test in a fresh Electron
window. The test checks that the shop received the form and that the runner
reported the right result. The separate missing executable test expects
one blocked check and no app failures.

The discovery test starts with all five buttons in one window. It reads
their names in screen order without pressing them. Each replay opens a fresh
window, checks that the menu still matches and presses one approved button.
The test supplies the expected receipt. A button alone cannot tell us what
the right total is.

This is for isolated test apps only. The shop uses a temporary browser
session and only allows requests to its local server. The saved menu holds
button names and a hash of the screen, not launch instructions or expected
results. This does not enable `af explore` for desktop apps.

| What to check | Written Electron tests | Automatic Electron discovery |
| --- | --- | --- |
| Find actions | Find and press the button by its accessible name. | Read the names of distinct, enabled buttons. |
| Try alternatives | Only the named action is tested. | Try each approved choice in a fresh window. |
| Detect a problem | Fail if the expected text is missing after submission. | Check the receipt against the test’s expected text. |
| Explain it | Report the action and missing text. No screenshot or trace. | Report which button was pressed and what text was missing. |
| Replay it | Follow the steps in the failure report or rerun the written check. | Reuse the saved menu. Stop before pressing if the screen changed. |

### Terminal screen checks

From `runner/`, run `node --test test/terminal-baseline.test.ts` after `npm ci`.
Each check starts a fresh shop, presses a numbered key and checks the receipt.
The shop prints the result near the right edge, past column 80 on the wide
screen. The tests check the width the shop saw and the action it received.
At 80 columns, each case is compared with its previous round. If the verdict
or reason changes, the test names both rounds and both results. A return to
the original result counts as another change. The wide screen is checked
separately because the size is different.

Run `node --test test/terminal-discovery.test.ts` to try the same shop without
supplying keys. The runner reads the numbered menu and saves the screen text
and size as JSON. Each choice starts a fresh shop. If the screen has changed,
the runner sends nothing and reports the check as blocked.

Discovery is for isolated test apps only. Test code chooses the app, the
allowed labels and the expected results. A saved menu cannot supply a command,
arguments or free text to type. This does not explore a shell or turn on
discovery for commands in your manifest.

| What to check | Written terminal tests | Automatic terminal discovery |
| --- | --- | --- |
| Find actions | Check the menu label and press its assigned key. | Read one digit per approved label. Reject missing, extra or duplicate choices. |
| Try alternatives | Each run tries one choice. No fallback is tested. | Try all five choices separately. No nested menus. |
| Detect a problem | Check the displayed result, not the stored order. | Check the receipt against the supplied result. Discovery cannot infer the right total. |
| Explain it | Compare the expected text with the receipt in the failure report. | Name the choice and show the expected and actual receipt. |
| Replay it | Repeat each case three times at 80 columns and once at 160. Check the reported size and key. | Replay the saved menu three times at 80 columns. Discover and replay a separate menu at 160. |

A missing command should block the check. On Unix, check that the command
is installed, executable and on the test program's PATH, or give its path
relative to the working directory. A program that starts, exits with code 1
and never shows the expected text still fails the check.

### Discover and replay your own numbered menu

Use `af-runner --terminal-menu` on Linux with Bubblewrap at `/usr/bin/bwrap`
and permission to create private namespaces. Run it from a directory with a
trusted, statically linked test build named `terminal-test-app` (not a link).
Only that file is mounted, read-only. The app starts with a cleared environment
and a separate network, with no host directories or services. If isolation
is unavailable the runner does not fall back to starting the app directly.

Here is a complete example from `runner/` after `npm ci`. It uses a C compiler
with static libraries and `jq` to save and replay the result.

```sh
runner="$PWD/src/main.ts"
folder=$(mktemp -d)
cc -static test/fixtures/reader-menu.c -o "$folder/terminal-test-app"
cd "$folder"
echo '{"heading":"Reader","checks":{"Contents":"Chapter list","Next page":"Page two"}}' > checks.json
node "$runner" --terminal-menu < checks.json > result.json
jq '{passed,failed,blocked,replay}' result.json
jq -s '.[0] + {replay: .[1].replay}' checks.json result.json | node "$runner" --terminal-menu
```

The first screen must show the heading followed by one to nine lines like
`7. Contents`. Each choice must take one digit without Enter. Approve every
choice by giving its exact label and the text you expect **after** pressing
it. Use printable ASCII up to 72 characters without double quotes or backslashes.
The default screen is 24 rows by 80 columns. Add `"cols":160` for a wider screen.
Keep test data public: the report includes the screens and saved menu.

The runner starts the app again for every choice. Check the counts as well as
the exit code: a blocked check is not an app failure and does not by itself
set a failing exit code. This mode does not support nested menus, commands,
scripts, external data files or apps that need shared libraries. It is a
runner option, not a setting in `antifailure.yaml`.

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
