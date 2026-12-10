# fixed

Masking could leave a column it had recognised as personal data unmasked.

A column that a built in rule or the Supabase preset recognised, an email or a
phone number, could end up "copied unchanged", or written into a drafted
masking.yaml as `preserve` automatically, when a CHECK constraint or a unique
index kept the built in transform from running. Before the change that added
CHECK support the plan refused such a column, which was annoying and closed;
the fallback that replaced the refusal was quiet and open. A recognised column
now gets a transform that can run (hash_hex for unique text, nullify for a
nullable column whose checks do not mention null) or the plan refuses it with
the constraint named and two ways out: write a rule with a transform that fits,
or write `preserve` yourself. `af mask init` writes no rule for such a column
and prints it under "Needs your decision". Only a column nothing recognised can
still be reported as copied unchanged or drafted as `preserve`.

An enumerated CHECK was recognised by looking for the text "IN (" in the
definition, so `CHECK (position('@' IN (email)) > 0)` marked an email column as
a harmless category and kept every address. The check is now read by a small
tokenizer that accepts only the form Postgres prints for a list of literals,
and a recognised column is never turned into a category by it. A literal 'NULL'
inside a check no longer counts as the check mentioning null.

A text array was written back through a type name edited out of a format_type
string, which broke on a quoted type name containing a parenthesis. The cast
now comes from the catalog.
