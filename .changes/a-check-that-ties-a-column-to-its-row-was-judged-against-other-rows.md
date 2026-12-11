# fixed

`af mask plan` refused a correct transform when a CHECK constraint tied the masked column to another column of the same row.

The CHECK probe took the masked values and tried each of them against 200 other rows, so a constraint such as "a key row has a 64 character hash and an OAuth row has none" rejected every value, and a correct `hash_hex` rule was refused as "2 of 2 sampled values". The probe now reads up to 200 rows, masks each row's own value, and judges that value with that row's other columns. Single column checks are tested as before. A value the column type cannot hold still counts as a rejection.
