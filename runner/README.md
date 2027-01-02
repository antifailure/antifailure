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

## Browser goals and required results

For `goals`, a `pass` with cause `explored` means the browser finished exploring.
`reached` says whether page text matched the goal at any point. It does not
prove an action produced the right result. To require a receipt, put an
expectation such as `"expect": ["\"Total: 18\""]` on a workflow instead.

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

Android's code is written and unit tested against the tree UiAutomator2
produces, and no run has driven a real application with it yet. Until one does,
the registry marks it unavailable and a job that names it is refused by name
instead of passing having tested nothing. The driver checks Android's system
crash events since launch, so a crash counts even if the app reopens. It
checks locally and reports the crash without copying the event text.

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

### Terminal screen checks

From `runner/`, run `node --test test/terminal-baseline.test.ts` after `npm ci`.
Each check starts a fresh shop, presses a numbered key and checks the receipt.
The shop prints the result near the right edge, past column 80 on the wide
screen. The tests check the width the shop saw and the action it received.
At 80 columns, each case is compared with its previous round. If the verdict
or reason changes, the test names both rounds and both results. A return to
the original result counts as another change. The wide screen is checked
separately because the size is different.

| What to check | Written terminal tests | Automatic terminal discovery |
| --- | --- | --- |
| Find actions | Check the menu label and press its assigned key. | Untested. The test supplies the key. |
| Try alternatives | Each run tries one choice. No fallback is tested. | Untested. |
| Detect a problem | Check the displayed result, not the stored order. | Untested. |
| Explain it | Compare the expected text with the receipt in the failure report. | Untested. |
| Replay it | Repeat each case three times at 80 columns and once at 160. Check the reported size and key. | Untested. |

A missing command should block the check. On Unix, check that the command
is installed, executable and on the test program's PATH, or give its path
relative to the working directory. A program that starts, exits with code 1
and never shows the expected text still fails the check.
