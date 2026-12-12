# added

An invariant can wait for something that happens after the workflows, such as a background worker finishing a job.

`invariants[]` gain optional `timeout` and `wait`. Without `timeout` nothing changes: the statement is asked once, after the workflows. With it the statement is asked again every `wait` (default 1s) until it returns no rows or `timeout` has passed since the first ask, and the last ask is always made at the timeout, so a result that arrives in time is seen. A SQL error ends the wait at once and counts as that invariant's failure; only a lost or refused connection is retried until the timeout. The report says how many checks it took and how long (`held after 3 checks in 2.4s`, `does not hold after 30s (31 checks)`), and shows only the last check's rows, exactly as a plain failure does.
