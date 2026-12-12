# added

Workflows marked `independent: true` now run at the same time, up to the smaller of 4 and the CPU count, or the number set with `af test --concurrency` or `AF_CONCURRENCY`. Workflows that are not independent keep their order and run one at a time, and two workflows that sign in as the same persona never overlap. Before this, every workflow ran one after another whatever the manifest said.
