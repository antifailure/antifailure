# security

Reported addresses are now only a path and parameter names: no host or port is kept, a quote inside a path no longer cuts an address short, a secret that contains a slash or a question mark is removed before addresses are reduced, and browser console messages are scrubbed too. Page text and response bodies read for the security checks stay inside the run and are never written to a report file or printed.
