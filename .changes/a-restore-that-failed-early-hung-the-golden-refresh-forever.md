# fixed

`af golden refresh` hung with no output when `pg_restore` failed early, and the
reason was never shown.

The copy waited for `pg_dump` before it looked at `pg_restore`, while still
holding the read end of the pipe between them. When the restore exited on its
first error, nothing was left to read what the dump wrote, the dump blocked in
its write, and the refresh waited for ever. Whichever of the two ends first now
decides: a failing restore closes the pipe and stops the dump, a failing dump
stops the restore, and an interrupt ends both. The restore's own error is
reported, cut to its first line and a SQLSTATE code if there is one, because its
later lines can quote a row of the source. Both the schema copy and the
platform table copy use it.
