# fixed

`af up --only web` started the web service with the developer's own `CRON_SECRET`, so `af cron run` was answered 401 by a correct route.

`--only` kept the named services and what they depend on, and dropped the scheduled routes because nothing depends on them. With no cron left in the narrowed manifest the environment never injected its own secret. A scheduled route that calls a kept service now stays with it. It starts nothing, so it costs no build.
