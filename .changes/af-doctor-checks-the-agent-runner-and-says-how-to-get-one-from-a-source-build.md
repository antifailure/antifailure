# fixed

`af doctor` did not check the agent runner, and the error for a missing one gave a remedy that fails the same way on a build from source.

The docs said doctor checked the runner and it printed no row, so a fresh machine found out at `af test` that none was installed, with AF-AGT-004 telling it to run `af runner install`, which fails with AF-AGT-004 itself on a binary built from source because there is no runner source beside it. Doctor now has an Agent runner row (a warning, since only `af test` and `af ci` need it) that names the runner it found or says what is missing, and the remedy says `af runner install --from <your antifailure checkout>/runner` when this binary has no source of its own. The error's next step says the same.
