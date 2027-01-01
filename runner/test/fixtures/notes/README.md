# Notes regression checks

From the runner directory, point AF_ELECTRON_BINARY at the installed Electron
executable. On Linux, run:

    AF_REQUIRE_DESKTOP=1 xvfb-run -a node --test test/notes.test.ts

For iOS, use a disposable booted iPhone Simulator on Apple silicon, with
Appium and XCUITest listening locally on port 4723. Set AF_NOTES_SIMULATOR
to that Simulator's UDID. Build and install the fixture before running:

    out=$(mktemp -d)
    bash test/fixtures/notes/build.sh "$out"
    xcrun simctl install "$AF_NOTES_SIMULATOR" "$out/Notes.app"
    AF_NOTES_SIMULATOR="$AF_NOTES_SIMULATOR" node --test --test-name-pattern='iOS Notes' test/notes.test.ts

The tests start a new local server for each run. They record each task and
repeat it with the shared runner. A setup error or a changed path is not
evidence of an app bug. The broken app must show the specific mistake.

| Action | Healthy | Broken |
| --- | --- | --- |
| Load notes when the server refuses | Error and retry | Claims there are no notes |
| Save a note when the server refuses | Both answers remain | Claims success and clears both |
| Press Save again while waiting | One write | Two writes |
| Export | Confirmation | Nothing changes |
| History | Back is available | No way back |
| Statistics | Opens | App crashes |

The broken home screen also has an unnamed button. Electron checks the
window in dark mode for faint text, a cut-off reminder and unreachable
actions, and checks that another local login window receives no input.
These are tests of known examples, not automatic discovery of defects.

The shared page checks cannot measure SwiftUI layout. On iOS, compare both
versions with dark mode, large text and landscape orientation. Check whether
the retention hint is readable, reminder text fits and every control can be
reached. Change appearance while editing a draft: the broken version loses
the label. Those iOS checks are manual, not counted as passing tests.
