# added

A route the hosting platform calls on a schedule was never called in an
environment, so the part of a pipeline that runs on a timer was untested while
the environment reported itself ready.

`af init` turned the crons in `vercel.json` into services of kind cron with a
path and no command, and `af up` built and started each one as a second copy of
the web service that nothing ever called. Now `af init` reads `crons` and
`schedules` from `vercel.json` and `vercel.ts`, writes each route that has a path
with its schedule, its method (the new `method` key, GET by default) and the web
service that serves it in `depends_on`, and reports a schedule that targets a
private function or a queue topic instead of writing a service that could never
fire. `af up` starts nothing for such a service. `af cron list` shows them and
`af cron run <name>` calls one now with the method and the `Authorization:
Bearer` header the platform sends. The secret is `CRON_SECRET`, made for the
environment from its identifier and a random key kept in `.antifailure/cron.key`, handed to the web service the route belongs to,
and never the value in your shell or secret store. `--expect-status` and
`--expect-body` assert on the response, and a refusal such as a 401 is shown
rather than hidden. The MCP tools `list_scheduled_routes` and
`fire_scheduled_route` do the same for an agent. Nothing fires on the clock.
