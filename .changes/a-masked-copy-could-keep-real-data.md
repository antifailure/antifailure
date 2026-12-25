# security

A copy of the database could keep real customer data and still be called clean. Saved
views (materialized views) kept what they held before masking, rows that a row security
policy hides from the masking role were left out without a word, an UPDATE rule could
send the real rows somewhere else, and a row the rewrite did not change was counted as
masked. Each of these is now masked or stops the run, and the check that follows reads
saved views and reports a table it could not read. A database password no longer
appears in the list of running programs while a copy is made, and a failed request to
Azure storage is reported without its access signature.

# fixed

`af down` said it removed a Neon or Xata branch it had never looked for. It now removes
the one this checkout began, and never one that another run made. A migration of the
control plane and the record that it ran are saved together. A migration that is over in
a moment is no longer reported as locking nothing, and pages behind a phone's menu are
inspected on a phone.
