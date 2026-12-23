# security

With a model key set, the page a workflow stood on was sent to the model
provider as it was. A page that showed the password of the test user it was
signed in as, in its text, its title, a button's name or its address, sent that
password with every step, and a recorded cassette kept it.

Passwords, authenticator seeds, one time codes, sign in links and session values
of the run, and every value the engine keeps out of its own output, are now
replaced by a mark before a prompt leaves the runner or is recorded. Parameter
values are taken out of addresses. The model can still press a button whose name
holds such a value.

If you have a recorded cassette, check it for passwords of your test users and
record it again.
