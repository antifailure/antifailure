# fixed

Docker Desktop died in the middle of an image build. The `af up` command then ignored SIGINT for more than ten seconds and had to be killed with SIGKILL, which left the environment half made.

The cause was that several cleanup paths detached from context cancellation using `context.WithoutCancel` so that a container created but not started could still be removed. They then called the Docker daemon with no deadline. A daemon that accepts the connection but never answers (which is what a dead Docker Desktop does) makes that call block forever, so the very first thing a SIGINT triggers is an unbounded wait. Additionally, the buildx CLI command used `exec.CommandContext` with piped stdout/stderr, and `cmd.Wait()` waited for the copying goroutines until every holder of the pipe closed it. A grandchild of the CLI (a credential helper, a buildx child) can hold it open forever.

Now every such cleanup is bounded at five seconds after an interrupt and ten seconds otherwise. The buildx child is abandoned two seconds after it is killed. A cleanup that was cut short leaves its resource recorded in the journal so `af down` removes it.
