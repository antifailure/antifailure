# fixed

`af mask init` wrote rules for tables Supabase owns, and masked time zones into text the application could not parse.

A fresh draft hashed `auth.schema_migrations.version` and the same for three other platform ledgers, and the golden refresh stopped with 42501 because the branch role cannot write them (and rewriting a migration version would have been wrong if it could). The Supabase preset now keeps the platform's own tables (the ledgers, `supabase_functions`, `net`) and says why. A column named `timezone`, `locale`, `currency`, `currency_code` or `country_code` (or ending in `_timezone`, `_locale`, `_currency`, `_country_code`) is kept as well: it was masked with free text, and the application logged about 190 "Invalid time zone" errors against the masked copy.
