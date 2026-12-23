# added

Antifailure can test an Android app.

Give a workflow `surface: android` and name the app in the `mobile` block. It opens the app on an emulator or a connected phone, does what the workflow says and keeps a recording. The app is told the address of the environment, a crash is a failure with the line it happened on, and a machine with no emulator is blocked and never passed. The new guide, Phone apps, covers iOS and Android.
