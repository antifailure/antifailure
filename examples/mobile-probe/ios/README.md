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

| Check | Written iOS tests | Automatic discovery |
| --- | --- | --- |
| Find actions | Find the named button and tap it. | Not tested. |
| Try alternatives | Only the named action is tested. | Not tested. |
| Detect a problem | Check the screen result, not a database write. | Not tested. |
| Explain it | Compare the expected text to the recorded screen after the tap. | Not tested. |
| Replay it | Rerun the command from a fresh app launch and compare reports. | Not tested. |
