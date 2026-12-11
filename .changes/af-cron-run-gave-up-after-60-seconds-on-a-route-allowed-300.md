# fixed

`af cron run` stopped waiting after 60 seconds for a route that is allowed to run for 300.

A scheduled route now gets the time its cron declares in `health_timeout` (a cron that calls a path starts no process, so the key means how long the route may take), 5 minutes when it declares nothing, and `af cron run --timeout` overrides both. A scheduled route no longer gets the 180 second readiness default written into its manifest.
