# added

The runner can now inspect an iOS or Electron application by itself, as it does
a website: it presses every control, fills in the forms, makes the text larger,
turns the screen, turns on dark mode and makes the backend fail. `af test` does
not start this yet, because the engine still asks for it on websites only. A
macOS job drives a real simulator and a real Electron window each night and when
the drivers change.
