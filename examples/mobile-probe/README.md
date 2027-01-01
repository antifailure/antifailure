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

Both scripts find the toolchain rather than assuming a path, and name whatever
is missing.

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

| Check | Written Android tests | Automatic discovery |
| --- | --- | --- |
| Find actions | Read the button names and press the requested one. | Not tested. |
| Try alternatives | No other route is tried. | Not tested. |
| Detect a problem | Check the exact receipt text. | Not tested. |
| Explain it | Report a missing result or crash without sharing screen text. | Not tested. |
| Replay it | Run the same case from a fresh shop and flag changes. | Not tested. |

The Android driver runs written workflows. It does not explore an app from
a goal or check what the shop saved in a database.
