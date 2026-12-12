# changed

The documentation now says exactly what runs in parallel: a run of consecutive `independent: true` workflows, at most four at once, never two that sign in as the same persona, each in its own browser window. It also documents the token usage line, and `af test --concurrency` is accepted by workload definitions.
