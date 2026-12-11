# fixed

`af init` drafted password personas for an application that signs in by an emailed code and also has a password form.

When the source calls `signInWithOtp` with an email the personas are drafted `login: email_code`, whether or not a password form exists, and the init output says how they sign in and how to switch to a password.
