# security

A single sign-on answer that was used once stays refused for as long as it could still
be accepted, and signing in with OpenID Connect has a time limit and a size limit.

# fixed

The Members page and the operator pages work for people who came from SSO or SCIM. SCIM
finds a user whatever the case of their address, answers a duplicate with 409 and a page
past the end with an empty list. Every console page names itself in the browser tab, the
menu on a phone holds the keyboard until it is closed, a sign-in link asked for too often
says how long to wait, and a click inside an operator panel no longer closes it.
