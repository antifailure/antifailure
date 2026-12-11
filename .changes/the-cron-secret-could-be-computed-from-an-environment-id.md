# security

The secret a scheduled route is called with could be computed by anyone who
knew an environment's identifier.

It was an HMAC of the identifier under a key written in the source, so the value
`af cron run` sends, and the value the web service checks, followed from the
identifier alone, and an environment reachable through a preview address could
have its scheduled routes called by an outsider. The key is now random, created
once per project in `.antifailure/cron.key` with owner only permissions and
never leaving it, so two projects, or two installations, give the same
environment different secrets. The value is never printed: a route that echoes
it back has it hidden in the response, and a key file that is the wrong size is
refused with an error that names the file and not its content.
