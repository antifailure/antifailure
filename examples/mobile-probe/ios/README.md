# Check the iOS shop

From the repository root, with Node 22.18 or later:

```sh
cd runner
npm ci
node --test test/ios-baseline.test.ts
```

With no simulator selected, this checks the iOS driver against a local server
that imitates Appium. A separate check stops the server and requires the
runner to report missing Appium as a setup problem. Neither checks an app.

## Run on a simulator

Use an Apple silicon Mac with Xcode, an iOS 17 or newer iPhone simulator
and [Appium with XCUITest](../README.md). Start Appium on port 4723.
Use a dedicated simulator: the test installs or replaces dev.antifailure.probe
and records the screen. In another terminal, from runner/:

```sh
xcrun simctl list devices available
# Replace the example value with the identifier beside the iPhone.
AF_IOS_SIMULATOR='YOUR-IPHONE-UDID' node --test --test-name-pattern='iOS Simulator:' test/ios-baseline.test.ts
```

Check that the simulator test actually ran. It builds the app and runs the
[ten shop cases](../../../runner/test/platform-cases.ts) three times without
retries. Each launch gives the app a button and the text to show only after
a tap. The written expectation stays the same for both versions.

Keep the test output and the temporary folder printed by the test. Each case
has a JSON report with the steps, screen text and verdict, and a video.
Expect 15 passes and 15 deliberate failures. Count a broken case that passes
as a miss and a working case that fails as a false alarm. Keep blocked checks,
missing taps and missing recordings separate. No simulator results are
claimed from Linux.

If a case changes verdict or reason between rounds, the test fails and
names both rounds and results. A return to the original result is also
reported, so a temporary problem cannot disappear in the final round.

## Discover and replay local button paths

Only use a dedicated simulator and a disposable test build with synthetic
data, no external connections and no persistent state. The command checks
the booted simulator and foreground app, but cannot isolate the app's network
or clear its database. Each path relaunches the app with AF_IOS_DISCOVERY=1.
Use that flag to reset test data. Appium and its logs must stay local.

From runner/ on the Mac described above, with the simulator booted:

```sh
export AF_IOS_SIMULATOR='YOUR-IPHONE-UDID'
export AF_ISOLATED_TEST_APP=dev.antifailure.probe
out=$(mktemp -d)
app=$(../examples/mobile-probe/ios/build.sh "$out")
xcrun simctl install "$AF_IOS_SIMULATOR" "$app"
node src/ios-paths.ts discover "$AF_ISOLATED_TEST_APP" "$out/paths.json"
node src/ios-paths.ts replay "$AF_ISOLATED_TEST_APP" "$out/paths.json"
```

Expect four paths: add, delivery, delivery then pickup, delivery then ship.
To try a regression, change the pickup result in DiscoveryShop, rebuild and
install, then repeat **only replay**. It should report the changed screen
after the pickup tap. Exit 1 means a difference, 2 means blocked.

For another offline test build, mark safe buttons with unique accessibility
identifiers like af-test-pickup (lowercase letters, digits and hyphens).
XCUITest can use the label as the name if no identifier exists, so reserve
that prefix for safe actions only. Use fixed, non-sensitive names. The new
local file stores these names and hashes, not screen text, images or videos.
Keep it private: someone could guess short text from hashes. Use a known
good build as the reference. A match does not prove the reference was right.
Changing text such as clocks can cause differences. Only stable screens
are suitable. The runner watches for ten seconds
after each tap and requires two matching reads 300 ms apart without an
activity indicator. Results that arrive later can still be missed.

| Check | Written iOS tests | Automatic discovery |
| --- | --- | --- |
| Find actions | Find the named button. | Find visible, enabled af-test- buttons, not fields or gestures. |
| Try alternatives | Only the named action. | Expand each distinct screen once, up to 32 paths and five taps per path. |
| Detect a problem | Check an expected result. | Compare screens to a saved run, not database writes. |
| Explain it | Compare expected and recorded text. | Report the first different path, step and button, not the text. |
| Replay it | Run the written command again. | Relaunch and check every saved tap until the first difference. |

Run `node --test test/ios-paths.test.ts` for simulated Appium checks.
These do not build the sample or prove it works on an iOS simulator.
