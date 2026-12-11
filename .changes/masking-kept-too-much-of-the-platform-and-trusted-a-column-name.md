# security

The Supabase masking preset kept whole platform schemas, and a column name alone was enough to keep a column.

An earlier change kept `net.*` and `supabase_functions.*` untouched. pg_net's queue and responses hold request URLs, Authorization headers and bodies, and `supabase_functions.hooks` holds webhook payloads, so a copy of those would have carried data. Only the six migration ledgers are named now, one by one, and the Supabase rules apply only to a catalog that is Supabase's. Those schemas are never copied from production, which a test now pins. Columns named `timezone`, `locale`, `currency`, `currency_code` or `country_code` are kept only when every sampled value is a member of the standard set, no longer by name or by a glob, and a rule you wrote now always beats a built in one, where a built in rule that named the column's type used to outscore it.
