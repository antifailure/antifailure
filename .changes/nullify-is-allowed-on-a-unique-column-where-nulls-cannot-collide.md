# fixed

A rule that sets a unique column to NULL was refused with "nullify does not preserve uniqueness", though it cannot collide.

Postgres treats NULLs as distinct in a unique index, partial or not, unless the index says `NULLS NOT DISTINCT`. The plan refused nullify on any column with a unique index, including one whose predicate leaves NULL out. It now reads the index (`indnullsnotdistinct` and the predicate) and refuses only where two NULLs really are equal.
