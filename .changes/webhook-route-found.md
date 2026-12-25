# fixed

`af doctor` warned that a webhook route was missing when the application serves it.

The check read routes only from frameworks that make a route out of a file, such as Next.js. An API written with Hono, Express, Fastify or Koa beside a Next.js app was reported as having no webhook route, although it had one. Doctor now also reads routes that are added in code, such as `app.post('/webhooks/stripe', handler)`, and it warns only when it has read the service that receives the delivery and the route is not there. When the code does not settle it, doctor says that the route was not checked.
