---
title: Phone apps
description: Testing an iOS app on the simulator or an Android app on an emulator, from the same manifest and the same run as your other workflows.
sidebar:
  order: 28
---

A workflow can use an iOS or an Android app the way it uses a website. You write
what a person does and what proves it worked. Antifailure opens the app, types,
presses, and says whether it did.

```yaml
mobile:
  id: com.example.ledger
  app: build/ledger.apk

workflows:
  - name: sign-in
    surface: android
    persona: ada
    description: Sign in and confirm the greeting.
    expect:
      - '"Welcome back"'
```

`surface` is `ios` or `android`. `mobile` names the app, once:

- `id` is the bundle identifier on iOS, or the package name on Android.
- `app` is the built app to install: a `.app` built for the simulator, or an
  `.apk`. Leave it out to use an app that is already installed.
- `device` is the simulator's identifier, or the serial `adb devices` prints.
  Leave it out to use the one that is running.

Each workflow also names one of your [test users](/docs/guides/personas). All the
workflows in one manifest use the same surface, so an app built for both
phones has one manifest for each.

## What the machine needs

Both need [Appium](https://appium.io), which is what presses the buttons.
Install it once, with the driver for your phone, and leave it running:

```sh
npm install --global appium
appium driver install uiautomator2   # Android
appium driver install xcuitest       # iOS
appium server --address 127.0.0.1 --port 4723
```

iOS also needs a Mac with Xcode. The first run on a machine builds a helper app
and takes minutes. Later runs take seconds.

Android also needs the Android SDK and either a running emulator, a connected
phone, or one emulator image, which Antifailure starts for you. On Linux an
emulator needs KVM. Antifailure looks for the SDK in `ANDROID_HOME`, then in the
place Android Studio puts it.

When something is missing, every workflow is blocked and the report names what
to install. A run with no phone never passes.

## Reaching the environment

Your app has to talk to the copy of your service that Antifailure started, not
to production. Its address is given to the app each time it opens, as
`AF_BASE_URL`: an environment variable on iOS and an intent extra on Android.

```java
String address = getIntent().getStringExtra("AF_BASE_URL");
```

```swift
let address = ProcessInfo.processInfo.environment["AF_BASE_URL"]
```

Read it in builds made for testing, and use your usual address when it is not
there.

The address is usually on `127.0.0.1`, which on an Android device means the
device. Antifailure forwards that port for the length of the run, so the address
works as it is. It is plain HTTP, which Android refuses unless the build allows
it with `android:usesCleartextTraffic="true"`.

## A worked example

[`examples/mobile-probe`](https://github.com/antifailure/antifailure/tree/main/examples/mobile-probe)
is a small app with a small service behind it. Its manifest has one workflow for
each answer a run can give. With an Android emulator image and Appium installed:

```sh
examples/mobile-probe/android/build.sh
cd examples/mobile-probe
af up
af test
```

| Workflow | What the app does | Verdict |
| --- | --- | --- |
| `sign-in` | Shows the greeting after the button is pressed. | passed |
| `check-connection` | Shows a sentence only the service has. | passed |
| `long-list` | Shows the row at the bottom of a list of sixty. | passed |
| `delete-account` | Shows "Something went wrong". | failed |
| `open-report` | Crashes. | failed |
| `order-history` | Shows nothing for or against what was expected. | unverified |

To run the same app on the iOS simulator, build it with
`examples/mobile-probe/ios/build.sh` and use a manifest with these blocks:

```yaml
mobile:
  id: dev.antifailure.probe
  app: ios/build/Probe.app

workflows:
  - name: sign-in
    surface: ios
    persona: visitor
    description: Sign in and confirm the greeting.
    expect:
      - '"Welcome back"'
```

## How it finds things

It reads the app the way a screen reader does, through the names of its buttons
and fields. Write the name of a button in the description, as in `Press Delete
Account`, when it is not an obvious one such as Sign In or Continue. A button
that is only an icon needs a label, on iOS an accessibility label and on Android
a content description. Without one neither Antifailure nor a person using a
screen reader can tell what it is.

On Android, what is below the screen is not there until somebody scrolls to it.
When nothing on the screen moves the workflow forward, Antifailure scrolls down,
up to twenty times, before it says something is missing. If there is still more
after that, the workflow is blocked, not failed.

## Each workflow starts fresh

The app is closed and opened again before each workflow. On an Android emulator
its saved data is erased too, when `app` says which build to install, so a
workflow does not start signed in as the one before it. An app on a connected
phone keeps its data, and so does an app on the iOS simulator. There, write each
workflow so that it works either way.

## When the app crashes

On Android the workflow fails, and the report has the error and the line in your
code, from the device's own log. It fails even if the app came back and showed
the right words. On iOS a crash is not recognised as one yet: the workflow is
judged on what is left on the screen.

## The recording

Every workflow keeps a video of the screen, at most three minutes long on
Android. It is in the run's artifacts.

## What it does not do

- It taps, types and scrolls down. It does not swipe sideways, pinch, or rotate
  the phone.
- A web page inside an Android app is read like the rest of the app. If the
  device hands over nothing of what is in it, the report says so and the
  workflow is unverified.
- It answers no question about fingerprints, notifications or the camera.

Related: [workflows](/docs/guides/workflows), [desktop
workflows](/docs/guides/desktop), [test users](/docs/guides/personas).
