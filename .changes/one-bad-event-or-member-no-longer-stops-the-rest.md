# security

A sign-in by emailed link is now held to an organization's single sign-on requirement,
as signing in with GitHub is. An audit destination written with a dot at its end is
checked like the same one without it, and the operator audit log opens in a spreadsheet
as text and never as a formula.

# fixed

"Sync from GitHub" matches people by their GitHub id. It no longer empties the email and
name of an account that existed, removes somebody who changed their name there, stops at
a member who came from SSO or SCIM, or removes everybody after the first two thousand.
An organization that waits out its paid period gets an export link that opens. One odd
character in an event no longer keeps a run's results from arriving, a database restart
no longer ends the control plane, and one organization's failing audit collector no
longer stops the audit streams of others. Every Resend event has an id of its own and a
signature that Svix's library accepts.
