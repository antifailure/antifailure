# security

An environment's Supabase branch inherited production's mail provider, so it could have sent real mail.

A branch's auth config starts as a copy of the parent project's, including a custom SMTP host, user and password. In a real run the branch carried the production mail provider's settings. At `af up` the environment's own branch now has its SMTP host and port pointed at a sink that accepts nothing, its SMTP user and password cleared (never read), and its mail rate limit set to the minimum, in the same guarded call that sets its site address; the call is refused for the production project and the default branch, and it reads the host back to prove the branch kept it. The page's own code step is unavailable on a branch because Antifailure disables its mail on purpose; `login: session` is the supported sign in. Tested against a fake Management API with canary credentials; a real branch run is still to prove that minting and verifying are unaffected.
