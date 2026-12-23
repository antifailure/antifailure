# The mobile probe app

The smallest application that can prove a mobile driver end to end, built twice:
once in SwiftUI for iOS and once in Java for Android. Both halves carry the same
first three controls with the same accessible names, so one workflow sentence
drives both surfaces and any difference in the verdict is a difference in the
driver rather than in the application.

It exists because "the driver compiles" is not evidence that the driver works.
The runner's mobile tests read accessibility trees, which proves the
normalization; this proves the rest of it against a real device: it boots, the
app installs and launches, the accessibility tree comes back, a control is found
by its accessible name, text is typed, a button is pressed, and the verdict is
what it should be.

Both halves have been driven this way. The Android half is driven again every
night, and on every change to the drivers, by `.github/workflows/android.yml`.

## What it shows

Three controls and two state changes:

- `Email`, a text field.
- `Sign In`, which makes `Welcome back` appear.
- `Delete Account`, which makes `Something went wrong. Please try again.` appear.

The Android half has three more, each for something a real device does that a
page in a browser does not:

- `Check Connection` shows a sentence from the service in `server/`, which is
  nowhere in the app. Seeing it proves the app reached the environment.
- `Open Transfers` opens a list of sixty rows. Android builds only the rows it is
  showing, so the last one has to be scrolled to.
- `Open Report` crashes, and leaves a healthy looking home screen behind.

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

## Running it

The [guide](https://antifailure.dev/docs/guides/mobile) says what to install.
Then, for Android:

```sh
android/build.sh
af up
af test
```

`antifailure.yaml` holds the workflows and says beside each one what it should
answer.
