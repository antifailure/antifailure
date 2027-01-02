# The mobile probe app

The smallest application that can prove a mobile driver end to end, built twice:
once in SwiftUI for iOS and once in Java for Android. Both halves carry the same
three controls with the same accessible names, so one workflow sentence drives
both surfaces and any difference in the verdict is a difference in the driver
rather than in the application.

It exists because "the driver compiles" is not evidence that the driver works.
The runner's mobile tests read accessibility trees, which proves the
normalization; this proves the rest of it against a real device: it boots, the
app installs and launches, the accessibility tree comes back, a control is found
by its accessible name, text is typed, a button is pressed, and the verdict is
what it should be.

The Android app also has a [shop for the emulator checks](#check-the-android-shop-on-an-emulator).

## What it shows

Three controls and two state changes:

- `Email`, a text field.
- `Sign In`, which makes `Welcome back` appear.
- `Delete Account`, which makes `Something went wrong. Please try again.` appear.

The failure path is the half that is easy to leave out and the half that
matters. A driver that can only show a workflow passing has proved that it can
say yes. The product's job is to say no about an application that is broken, so
the app has to be able to break on purpose. `Something went wrong` is one of the
sentences `runner/src/workflow.ts` recognises as a screen showing a failure
instead of a result, which is what turns an unmatched expectation from "nothing
was proved" into "this did not work".

Together the three verdicts a run can honestly reach are all reachable here:

A workflow that signs in and expects `Welcome back` PASSES.

A workflow that presses `Delete Account` and expects `The account was deleted`
FAILS, and the report quotes the sentence the app showed instead.

A workflow that expects `Your order history`, which this app never shows,
comes back UNVERIFIED.

The third is not a weaker failure. Nothing on the screen argues either way, so
the run proved nothing, and saying so is the honest answer.

## Building

Neither half needs a project file, and that is deliberate: an `.xcodeproj` and a
Gradle wrapper are both generated, merge hostile, and unnecessary for something
this size. Each `build.sh` is the entire build and is readable top to bottom.

```sh
ios/build.sh          # needs Xcode. Writes ios/build/Probe.app
android/build.sh      # needs an Android SDK and a JDK. Writes android/build/probe.apk
```

`ios/build.sh` compiles with `swiftc`, writes an `Info.plist`, and signs ad hoc,
which needs no developer account and no provisioning profile.
`android/build.sh` links the manifest with `aapt2`, compiles with `javac`, dexes
with `d8`, aligns with `zipalign` and signs with a keystore it generates on the
spot, so no key is committed and none has to be found.

If a build tool is missing, the script exits with an error and prints the
path to `probe-ios-build.json` or `probe-android-build.json` in the output
folder. The report says which tool to install. It marks setup as blocked:
no app steps ran. The next build for that platform clears the old report.
A compiler error still stops the build without a missing-tool report.

When you call the runner directly with an enabled mobile driver, missing
simulator tools or Android platform tools also block each requested workflow.
The runner prints the results as JSON on standard output, explains the setup
problem on standard error and exits with code 1.

## Running a workflow against it

The drivers need an Appium server, which is an external tool in the same way the
engine binary is. Install it once:

```sh
npm install -g appium
appium driver install xcuitest
appium driver install uiautomator2
appium server --port 4723
```

Then a job document naming the `ios` or `android` surface drives it. The
`mobile` block says which device and which application; leaving the device out
picks the booted simulator, or the only running Android emulator.

```json
{
  "surface": "ios",
  "artifacts": "/tmp/af",
  "mobile": { "id": "dev.antifailure.probe", "app": "examples/mobile-probe/ios/build/Probe.app" },
  "workflows": [
    { "name": "sign in", "description": "Sign in and see the greeting.", "expect": ["Welcome back"] }
  ]
}
```

The first iOS run on a machine builds WebDriverAgent with `xcodebuild`, which
takes minutes. Later runs reuse the build and take seconds. The driver's default
timeout allows for it, because a short one reads exactly like a broken driver.

## Check the Android driver

Use a disposable emulator without the probe installed. Start Appium with
`UiAutomator2` on localhost port 4723. Set `ANDROID_HOME` to the SDK folder and
`ANDROID_SERIAL` to the emulator serial shown by `adb devices`. From the repo root:

```sh
bash examples/mobile-probe/android/build.sh
node --test runner/test/android-probe.ts
```

The check installs the probe, signs in, checks that the next workflow starts
signed out, and tests a failed deletion and missing order history. It also
contacts a local server, scrolls to the last transfer and opens a report that
deliberately crashes. The driver removes its installation and port forwarding.
Recordings stay in a temporary folder on this machine.

For your own app, the driver passes the local server address in the
`AF_BASE_URL` launch extra. It resets data between workflows only for apps it
installed. An app already on the emulator keeps its data, so use a fresh
emulator if a test must start signed out.

## Check the Android shop on an emulator

Use a disposable emulator, not a personal phone. The probe has no accounts,
payments or database. Each button replaces the shop with a receipt. A switch
on the test activity makes it show the wrong receipt after the same press.
For example, **Place order** should show **Orders: 1**, not **Orders: 2**.

Start Appium with the `UiAutomator2` driver on localhost port 4723.
Set `ANDROID_HOME` to the SDK folder and put its platform tools on your
path. With the emulator running, start in the repository root:

```sh
adb devices
export ANDROID_SERIAL=emulator-5554  # use the serial from adb devices
bash examples/mobile-probe/android/build.sh
adb install examples/mobile-probe/android/build/probe.apk
cd runner
npm ci
node --test test/android-emulator.ts
node --test --test-name-pattern='no Appium server' test/mobile.test.ts
```

Each build signs the probe with a fresh key. If you rebuilt it, remove the
old copy from the test emulator with `adb uninstall dev.antifailure.probe`
before installing. This deletes the probe's data.

The first test runs the same ten cases as the web test in three rounds.
Each case restarts the app and opens the shop. Only setup uses adb to pick
the version. Appium finds and presses the button by name. The test checks
the reported step and the receipt, so a missing button cannot count as a
caught bug. A correct run has 15 passes and 15 expected failures.
If a result changes, the test
and new verdicts and reasons.
It also runs three extra checkouts. Only the middle checkout is broken.
The test must flag both the failure and the recovery. Screen text and
recordings stay local. The second command points to a port without Appium
and checks for a blocked result.

### Discover and replay the shop buttons

With the same disposable emulator and local Appium server, run this from
`runner/`:

```sh
node --test --test-reporter=spec test/android-discovery.ts
```

The test reads the working shop's buttons from Android, opens a fresh shop
for each one and saves the button and its receipt in memory. It then checks
that it found the five known actions and that the starting receipts are
correct. It replays each press on both versions three times. Look for 15
matching receipts and 15 changed receipts. A missed change, a false alarm
or a different receipt than the one the example deliberately shows fails
the test. A missing Appium server blocks the check before any press.

To replay after discovery exits, use two separate commands instead. Keep
the file in a private local directory outside the checkout:

```sh
shop_dir=$(mktemp -d)
SHOP_SAVE="$shop_dir/paths.json" node --test test/android-discovery.ts
SHOP_REPLAY="$shop_dir/paths.json" node --test test/android-discovery.ts
rm -r "$shop_dir"
```

Save checks all five working receipts before creating a new file. It never
overwrites an existing file. Replay reads that file without learning a new
baseline. If the starting screen changes, including the button order, the
test stops before pressing a button. To check this, remove one button in
the example, rebuild and reinstall the app, then repeat just the replay
command before deleting the file. Uninstall the old probe first because
each build uses a new signing key.

The file contains a version and SHA-256 fingerprints of the starting
screen, buttons and receipts. These are not encryption: someone who knows
the example can guess the values. Use only this disposable shop. Run Appium
on loopback without saving its output, which can include screen text:
`appium server --address 127.0.0.1 --port 4723 >/dev/null 2>&1`.
The test prints case IDs and results, not button labels or receipts. It
takes no screenshots or video.

| Check | Written Android tests | Automatic discovery in this example |
| --- | --- | --- |
| Find actions | Read the button names and press the requested one. | Read all named buttons on the first screen. |
| Try alternatives | No other route is tried. | Try each button separately. |
| Detect a problem | Check the exact receipt text. | Compare with the working shop's receipt. |
| Explain it | Report a missing result or crash without sharing screen text. | Name the case and say whether the receipt changed. |
| Replay it | Run the same case from a fresh shop and flag changes. | Find the saved button by name after restarting the shop. |

Only the example test discovers buttons. The Android driver still runs
written workflows. This does not test journeys with multiple steps or what
the shop saved in a database.
