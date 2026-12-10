# fixed

Previously `af down` with a dead Docker daemon removed the database branch only by luck of ordering, and then told the reader the build had no way to delete a container at local. The runtime sweep ran first and could wait forever on a daemon that accepts connections but never answers, blocking the database branch removal (a paid cloud resource billed by the hour) behind an unbounded label sweep.

Now `af down` runs provider side first: the database branch and every datastore are destroyed before the runtime is probed. A single bounded ping (default 10 seconds) replaces the unbounded wait, so a daemon that accepts and never answers turns an infinite wait into a bounded one. If the probe fails, teardown emits one clear pending sentence that names the exact command to finish: "Start Docker, then run: af down --branch feature-x". The journal records stay live so the next `af down` after starting Docker finishes them. The exit code remains 10 (AF-RUN-030) while anything is still pending, because something is still there, and the sentence tells how to finish.

The suggested command is quoted for a POSIX shell so a branch name cannot run anything when pasted.