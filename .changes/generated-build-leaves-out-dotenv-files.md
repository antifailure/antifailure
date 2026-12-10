# security

A build from a generated Dockerfile copied `.env.local` and every other dotenv
file into the image. The build context left out only `.git` and
`node_modules`, so in a repository with no `.dockerignore` the values on your
machine, usually production's, were inside the image and, for a framework that
reads `.env.local` at start such as Next.js, live in the service under every
name the manifest did not set.

A generated build's context now never holds `.env` or any `.env.*`, in any
directory. Templates are kept: a file ending in `.example`, `.sample`,
`.template` or `.defaults`. A rule in your `.dockerignore` that re-includes a
file, such as `!.env.production`, still wins. A Dockerfile you wrote is
unchanged: only your `.dockerignore` decides.

If a service relied on a value that only a dotenv file in the image supplied,
name it in the service's `env` in the manifest.
