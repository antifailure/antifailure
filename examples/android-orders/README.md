# Did the Android order reach the shop?

The app always shows the same receipt in these cases. After the second tap,
the app itself posts to a fresh local copy of the shop, except in the missing
case. The test driver sets the case before launch. It never sends the order.

## Run it

Use a disposable Linux host with local Docker, Go 1.25 or newer, Python 3,
JDK 17, the Android SDK (set ANDROID_HOME and put adb on PATH), and the
repository's built af and installed runner dependencies. Start a clean
Android 11 emulator as emulator-5554 and local Appium with UiAutomator2
on port 4723. Leave host port 46000 free for the first local service.
The app uses 10.0.2.2 to reach that host port and checks the shop's
readiness header before posting. Do not use a phone or a shared host.

From this directory:

```sh
GOWORK=off go test ./...
AF_RUNNER="$(realpath ../../runner/src/main.ts)" python3 verify.py
```

Set AF to an absolute executable path if af is not on PATH. The script builds
the service and debug APK in a temporary directory, installs the app, clears
its data before each run and uninstalls it at the end. Each af test saves
decisions or replays a saved run. The script checks the four identical UI
events and rejects checkout IDs, fingerprints, fixture labels or order bodies
in CLI output and saved decisions. Keep local recordings and Appium logs
private and discard the host and emulator after testing.

| Change from working | App verdict | First difference on replay |
| --- | --- | --- |
| No order | Fail | 1: order-received |
| Two orders | Fail | 2: order-not-repeated |
| Wrong contents | Fail | 3: order-contents |
| First check cannot start | Blocked | 1: order-received |
| Restore one correct order | Pass | None |

Changed replay exits 8 even when the app verdict is blocked (fresh exit 9).
Replaying a missing order against wrong contents first differs at check 1.
Replaying a duplicate against wrong contents first differs at check 2.
Both comparisons are between failures: the earlier check now passes.

## What your app must supply

Point a test build at the copy. Count order submissions there and remember
whether any failed the expected contents test. Finish recording before
returning success. For work that finishes later, wait for completion before
checking.

The launcher generates a random ID before every run, including replay.
It gives the app a private file with that ID in its name and passes a
SHA-256 fingerprint of that ID to the three checks in a temporary manifest.
The app reads its ID at launch and sends it in the X-Checkout-Run header.
The shop computes the same fingerprint before storing the count. Normal
check reports can show the command arguments, so the raw ID never goes
in those arguments. A late delivery still counts against the original checkout.
An order from an earlier run cannot satisfy today's check, even on a reused copy.
The checks only read the records. No clock or reset between orders is needed.

Use the launcher, not a saved copy of its temporary manifest. The template
names an absent check program until the launcher supplies a fresh ID.
Never reuse an ID or share an app installation or working directory between
concurrent runs. For multiple buyers, use a separate ID for each checkout.
Discard the disposable shop after testing. It retains one entry per ID
that placed an order.

Declare three separate commands in checks, in the order above. Each exits
zero on success and one for a mismatch. The final argument
`--af-evidence-v1` tells af that exit two means the check could not
read the evidence. A missing or incomplete file blocks the checks.
A readable file without this checkout fails the first check. The last two deliberately pass for
zero orders: only the first check tests presence. The unavailable case
removes the first executable from the command path, not the order.

The copy stores a count and mismatch flag per checkout fingerprint. Decisions record
the check results, not the order. This proves what reached this handler,
not that a database write succeeded or what else the phone contacted.
Phone calls remain unobserved; the copy's outbound rules do not cover them.
