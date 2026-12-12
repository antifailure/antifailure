# security

An environment's Supabase branch kept production's mail provider because the call that was meant to clear it was rejected, and `af up` still said it worked.

The call sent a number as text, which the Supabase Management API refuses, so the whole patch failed: the branch kept production's SMTP settings and site address and `af up` only printed a warning. The call now sends correctly typed values, clears the branch's custom SMTP in its own request before the site address is set, and reads the branch's settings back. If it cannot show that production's mail provider and credentials are gone, `af up` removes the environment and exits with `AF-DB-050`; Antifailure sent no mail. What remains on the branch is Supabase's built-in mailer, which Supabase documents as delivering only to the project's team addresses at 2 messages per hour. The test fake now checks field types and the clearing behavior the way the live API does.
