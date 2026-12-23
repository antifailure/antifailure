# added

Antifailure can test an Android app.

Give a workflow `surface: android` and name the app in the `mobile` block. It opens the app on an emulator, does what the workflow says and keeps a recording. The app is told the address of the environment, a crash is a failure with the line it happened on, and a machine with no emulator is blocked and never passed. Your own phone is never used unless you allow it by its serial with `AF_ALLOW_DEVICE`; a manifest cannot. The new guide, Phone apps, covers iOS and Android.
