---
title: Masking
description: Replace personal data in the copy of your database, and keep the shapes, formats and joins your app needs.
sidebar:
  order: 2
---

Antifailure reads production with `pg_dump` and replaces personal data only
in the copy. Each column's rule decides what your tests can still check.
[A scan](/docs/concepts/verification) looks for personal data left behind.
It refuses the copy if kept columns hold names of people or street addresses.

## Set it up

```sh
af mask init      # read the source database, write masking.yaml
af mask plan      # every column, the rule that matched, and why
af golden refresh # make a masked copy with the rules
```

Read the draft in `masking.yaml`. `af mask plan` refuses it until each column under
**Needs your decision** has a rule.

`af mask init` leaves an existing `masking.yaml` alone. `--force` replaces it,
including your edits. `af init` writes the same draft if it can reach the source.

In a running environment, `af mask preview` shows a few rows before and after.
**It prints the actual values.** Use `af golden refresh` for a fresh copy.
`af mask apply` permanently overwrites an unmasked branch. It refuses a
masked branch because masking twice can bring back original values.

## Write a rule

```yaml
# masking.yaml
rules:
  - table: users
    column: email
    transform: email
    why: "customer addresses"

  - table: "*"
    column: "*_id"
    type: uuid
    transform: uuid_remap
    link: entity
    why: "keeps foreign keys joinable after remapping"
```

| Field | What it does |
| --- | --- |
| `table`, `column` | What the rule covers. `*` matches anything. |
| `type` | Only match columns of this Postgres type. |
| `transform` | How to replace the value. See [transforms](/docs/reference/transforms). |
| `link` | Columns with the same link mask the same value to the same result. |
| `why` | One sentence for the next reader. `af mask plan` prints it. |
| `satisfies_checks` | `true` says you checked that the result passes the column's `CHECK` constraints. |
| `keep_keys` | `true` says that the keys inside the JSON of this column are names of fields, not of people. They stay, and the values are still masked. Only for `phone`, `string_fpe` and `postcode`. |

Your rules beat the built in rules. The most specific wins. A `type` adds
specificity. A `*` in `table` does not reduce it. Ties go to the first rule,
so put a rule for one column above rules for many.

A rule for a table also covers the same columns in tables that inherit from it with
`INHERITS`, unless you write a rule for that table too. `preserve` is the exception.
It applies only to the table it names, because the tables below have rows of their own.

`af mask decide <schema.table.column> <transform> --why <reason>` writes one rule for you.

**A typo like `emial` can leave a column without your rule.** There is no
warning. Run `af mask plan` and check the transform after each edit.

### Keep joins working

With `string_remap:shape`, each column gets its own mapping. A declared
foreign key links both columns, including along a chain. Matching names
alone do not link columns. This prevents someone who knows one list of
codes from reading a different list.

If your app joins two columns without a foreign key, give both rules
the same `link` in `masking.yaml`. For example, a customer and its billing
profile can share a code.

```yaml
rules:
  - table: public.customers
    column: code
    transform: string_remap:shape
    link: billing
  - table: public.billing_profiles
    column: customer_code
    transform: string_remap:shape
    link: billing
```

**A link lets anyone with one list of codes read matching values in the
other column.** A repeated key can also reveal how often a record is used.
The plan refuses an explicit shape link if either sample has repeats.
For foreign keys it checks each referencing column and can choose a different
replacement for the whole key. Run `af mask plan` to see the decision.
Other transforms still share a mapping by default.

### Mask Stripe and other provider ids

A Stripe customer id points to one real customer. Use `prefixed_id`, which keeps
the prefix and replaces the rest with a hash of the same length:

```yaml
  - table: subscriptions
    column: stripe_customer_id
    transform: prefixed_id
    link: stripe
    why: "a live pointer into a real Stripe account"
```

### Mask encrypted columns

The scan cannot read encrypted `bytea` values, so give each one a rule. Use
`nullify` where the column allows null, or `hash_hex` where it does not:

```yaml
  - table: provider_keys
    column: ciphertext
    transform: hash_hex
    why: "the customer's sealed API key"
```

Your app will fail to decrypt the replaced value. Check that it handles that
error.

### Mask lists

`each:<transform>` replaces every element of a text array, for example
`each:email`. Nested arrays are refused.

## Columns with no rule

`af mask plan` starts with two counts:

```
Masking plan
  Read from the source named by AF_SOURCE_DATABASE_URL.
  231 columns across 55 tables, about 6111 rows.
  128 columns have no rule, and 128 of those are copied unchanged.
```

**Look at the second number first.** Those columns hold what production holds. The
same count appears in `af mask apply`, `af mask verify` and `af golden refresh`,
and in the `NO RULE` column of `af golden list`.

| Column | What happens |
| --- | --- |
| Postgres text, `varchar`, `char`, `citext` and domains over them | Some ordinary words and standard codes stay readable. Numbered codes can keep their format with `string_remap:shape`. |
| Long prose, sensitive column names, or too few distinct answers | Usually set to NULL where allowed. Otherwise replaced with made up text of the same length. |
| Text in a unique index | Scrambled in place only when Postgres estimates at most 200,000 rows. With a larger or unknown estimate, `string_remap` can change the length and turn digits into letters. |
| JSON | Replaced with empty JSON. |
| A list of text | Each element is replaced with generated text. |
| A list of JSON, `bytea` or another type that can hold text | Emptied. |
| `hstore`, `tsvector`, `ltree` | Emptied. |
| `inet`, `cidr` | Replaced with an address from a documentation range. |
| `bytea` | Emptied, or hashed if it must be unique or cannot be null. |
| Enums, and references such as `regclass` | Kept. |
| Numbers, dates, booleans, UUIDs | Kept, and not counted. |
| A migration tool's own table, such as `_prisma_migrations` | The migration names are kept. Your app needs them to start. |
| Anything else, such as a list of numbers or a point on a map | Copied unchanged, and counted. |

A code has 1 to 12 digits. Before them it can have up to six letters, all
uppercase or all lowercase, and one of `-`, `_`, `/` or `#`. It can end with
`-` or `/` and 1 to 6 more digits. Only ASCII counts. Codes like `100234`,
`INV-0042`, `2024/0017` and `ord_991-2` keep their length and the positions
of letters, digits and separators. A lone zero stays zero.

With no rule of yours, a common business prefix like `PO` can stay if every
numbered code in the whole column and its linked columns starts with those
exact letters in the same case. A saved `string_remap:shape` rule still
scrambles the letters too.

In a column using this rule, other text and unsafe codes become 16 letters.
File names and UUIDs written as text lose their format. A value like
`PO-17-draft` still breaks a cast to an integer. NULL stays NULL and an
empty string stays empty. A user name like `ann1984` can fit the pattern,
so give personal columns a rule of your own.

The sample needs at least 30 rows with text and at least 98% codes.
At most three prefixes are allowed, ignoring case and counting a missing
prefix as one. A pattern seen fewer than five times is rare. At most 5% of
codes may have rare patterns, or 20% in samples under 100 rows.

At least half the answers must be distinct. No answer may occur in more
than 10% of the rows. Counts ignore case and spaces at either end. Even
answers of equal length can give away their meaning by how often they occur.

The plan also checks column names against a fixed, mostly English list
of sensitive words. It includes some German, French, Spanish, Italian,
Portuguese and Dutch words. It cannot recognize every name. Built in rules
also recognize `phoneNumber` and `phonenumber` for `phone_number`.
Use the actual column name in your own rules.

The plan checks saved `string_remap:shape` rules again each time. If it
cannot get a sample, it uses the more cautious replacement. Run
`af mask plan` to see why. A short list of status codes can stay when a
`CHECK` limits the column to those codes. A name alone cannot prove that.

The rule needs room for 16 letters. Even if the sample contains only codes,
the plan tests a 16-letter replacement against checks and domains.
It skips range and list partition keys, exclusion constraints and columns
or indexes with a nondeterministic collation. It also skips columns used
by expression indexes, partial indexes, generated columns or checks local
to a partition. A custom constraint trigger on updates rules out this
format for the table.

To hide even the length and repeats, empty a column that allows NULL. Add a
rule like this to `masking.yaml` and run `af golden refresh`.

```yaml
rules:
  - table: public.orders
    column: delivery_hint
    transform: nullify
    why: "The copy does not need delivery instructions."
```

Existing rules still apply. An old `nullify` rule keeps emptying the column
until you change it.

### Ordinary words

Postgres columns can keep words like `paid` and `pending`. Some words can
also be names. They need a category as the last word of the column name.
`payments.method` can keep `card` and `events.kind` can keep `view`.
`label` and `state` do not qualify. A state can be part of an address.

Antifailure checks the whole column on each copy. It needs 1 to 60 distinct
values besides NULL. Empty strings count. Other values can have up to 40
characters and one to three listed English words. A space, `_`, `-`, `.`
or a capital can join words, as in `partiallyRefunded`. One digit or unlisted
word rules out the column. This check skips keys, columns in unique indexes
and sensitive table or column names.

**A name like Mark Card can pass in a category.** Mask it with a rule.

### Standard codes

Antifailure checks the whole column before keeping `currency`,
`currency_code` or `country_code`. Both `usd` and `USD` count. It checks up
to 2,000 distinct values for `timezone`, `time_zone`, `tz` and `locale`.
More values, a failed check or an unknown code mean the usual text rules apply.

**A valid `country_code` is kept even when it reveals a person's nationality.**
To empty it, use `transform: nullify` on that column in `masking.yaml` if
it allows NULL, then run `af golden refresh`.

### If your app stops working on the masked copy

The report lists the columns that were replaced. To keep one:

```sh
af mask decide public.orders.status preserve --why "a fixed list of states"
af golden refresh
```

Keep a column only when it holds nothing about a person.

### Copies made by an earlier version

Older versions could leave personal text in the copy or empty a column
that a migration needs to check. `af` refuses to branch those copies.
Make a new copy before deleting the old one.

```sh
af golden refresh
af golden gc --yes
```

A running environment keeps its database. Replace it with `af down`, then
`af up`. If you use a store, publish a new copy and delete the old one there too.

## Columns the plan refuses

`af mask plan` stops before anything is written when a rule cannot work. It names
the column, the reason and what to do.

### CHECK constraints

The plan tests your transform against the column's `CHECK` constraints on up to
200 sampled values, in a read only transaction with a 10 second limit. The values
are never logged or shown.

- If the masked values pass, the rule is accepted.
- If they fail, the rule is refused and the constraint is named.
- If the test cannot run, the rule is refused. Check the constraint yourself, then
  add `satisfies_checks: true`. Rules with this field are not tested.

For a column with no rule of yours, Antifailure tries several transforms and keeps
the first that passes. For a pattern such as `accent ~ '^#[0-9a-fA-F]{6}$'`, it can
write a transform named `matches:<pattern>`. A fixed list can be kept unless
a built in rule or a sensitive word in the column name marks it as private.

### Foreign keys

A column that other tables reference can be masked in two cases:

- The constraint is `ON UPDATE CASCADE`.
- The constraint is `ON UPDATE NO ACTION`, and both sides use the same transform
  and the same link.

`RESTRICT`, `SET NULL`, keys over several columns, and children with a different
rule are refused. You can make the constraint cascade, leave the rows out, or write
a `preserve` rule. An integer or UUID key that nothing recognizes as personal is
kept. A primary key also needs a transform that
[keeps values unique](/docs/reference/transforms#uniqueness), and no transform for
integers does.

The same holds for a key that points at a single partition, and for one that
points at a column the database computes from a masked one.

A masked value can move a row to another partition. If Postgres would delete or
empty the rows that point at it, the column is refused and the key is named. This
is the case for a key at a single partition, and before Postgres 15 for a key at
the whole table.

`DETACH PARTITION ... CONCURRENTLY` can be cancelled before it ends. Postgres then
hides the partition from its table, and masking the table would leave its rows as they
are. So the plan and the run are refused, and the message has the `FINALIZE` statement
that ends it. The partition is then a table of its own.

Some rows are out of reach for a key:

- rows of a table that inherits from the child
- rows where another column of the same key is `NULL`
- rows of other partitions, when only one partition has the key

Antifailure masks those rows itself, like the column that the key points at. The plan
lists them. If there are such rows, the plan is refused when a `preserve` rule keeps the
column, or when the login may not update it. It is also refused when the login may not
look for such rows in a table whose key points at a masked one. If the value gets there
only through another table, the run goes on. The plan and the run then name the columns
that nobody could look at.

A `NOT VALID` key can have rows without a parent, and the triggers of a key can be
switched off, for the whole table or for one partition. The child column then needs a
rule of its own, with the same transform and the same link.

After masking, Antifailure checks every affected foreign key for rows that lost
their parent. A login that cannot read both tables can still mask them while Postgres
enforces the key. Where Postgres does not, the plan is refused.

A table is read in pages that follow its primary key. If masking changes that key,
the table is read as a whole. Let nothing else write to the copy while it is masked. At
the end, a run stops when a table holds a different number of rows than were written.

### Triggers

Masking turns off a table's `UPDATE` triggers while it writes, then restores them.
This needs the table's owner, or a role that may set `session_replication_role`.
Without either, the column is refused and the triggers are named.

The same is done for rules on `UPDATE`, for the triggers of partitions, and for
those of a table that a foreign key updates.

## What is cleaned outside your tables

Rules cover the columns of tables. A copy holds data in other places too, and
masking takes care of them without a rule:

| Place | What happens in the copy |
| --- | --- |
| Materialized views | Emptied, then filled from the masked tables. One that was never filled stays empty. |
| Large objects | Emptied. Their numbers stay, so a column that points at one still works. |
| Statistics of the planner | Removed, then taken again from the masked rows. |
| Foreign servers, with their user mappings and foreign tables | Removed, with every view on top of them. |
| The `dblink` extension | Removed, with every view that uses it. |
| Subscriptions | Not copied. |

A foreign server has to go because the copy could reach your production database
through it. Your app gets an error when it reads a foreign table in the copy.

`af golden refresh` names each thing that it removed. If something cannot be
cleaned, the refresh stops and says what it is. One example is a materialized view
that reads another server through a function. Another is a role that is not a
superuser: it cannot remove the old statistics of an empty table, or of a column
whose statistics target is 0. The message names the table and the column and says what
to change.

Two materialized views that read each other through functions stop the refresh too,
because neither can be filled first.

A role that is not a superuser cannot remove the old statistics of a materialized
view either. If there are any, a view that can read them stops the refresh before
anything is masked. That is a view over `pg_stats`, and one that runs a query nobody
can know beforehand, for example through `EXECUTE` in a function. The message names
the view and the function.

**Masking does not change your schema.** A default, a comment, a function or an
enum label keeps its text. `af mask plan` names each one that holds what looks like
an email address, a phone number, a key or a connection string with a password.

## Phone numbers

The `phone` transform writes numbers that nobody can have, in the form the originals
had. The length, the spaces and the punctuation stay.

| Original | In the copy |
| --- | --- |
| `+14155550132`, `+44 7700 900123` | the digits start with `1000`: `+10006281940`, `+10 0062 819403` |
| `14155550132`, 11 to 13 digits, not starting with 0 | `10006281940` |
| `00447700900123`, 00 and a country code | `00100062819403` |
| `(415) 555-0132`, `07700 900123`, any other number | the digits start with `000`: `(000) 628-1940`, `00006 281940` |

No real number starts with `+1000`. In the numbering plan of `+1`, an area code
starts with 2 to 9. The [scan of the copy](/docs/concepts/verification) accepts
exactly these numbers. It still finds every other number written with a `+` and
without spaces, also in the same text.

- **The same number becomes the same made up number**, in every table and every
  database of a project. `+14155550132`, `1 (415) 555-0132` and `0014155550132` get the
  same digits. A number without its country code, such as `(415) 555-0132`, gets other
  digits.
- **Without the `+`, a number needs 11 to 13 digits to match the one that has it.** Numbers
  from Denmark, Norway and Singapore have 10 with their country code. So `+4512345678`
  and `4512345678` get different digits. Store them in one form.
- **A value can hold more than one number**, as in `+14155550132, +14155550199`. Each
  of them becomes a made up number. When two numbers of different forms have only spaces
  between them, more of their digits become 0, and they do not match other tables. A
  comma always separates numbers, so `415,555,0132` counts as three short ones.
- **Other words in the value are replaced too**, because they can be a name. Words that
  say what a number is stay, such as `ext`, `tel` and `mobile`. The
  [reference](/docs/reference/transforms) lists them.
- **Two people can get the same made up number.** A `+` number with 11 digits
  leaves ten million possibilities, and a number with 7 digits leaves ten thousand. So a
  column with a unique index does not use `phone`. The built in rules use `hash_hex`
  there, and a rule of your own is refused before anything changes.
- **The country is not kept.** A constraint for the general form, such as
  `^\+[1-9]\d{1,14}$`, accepts the new number. A phone library can read it and says
  that it is not a valid number.
- **A constraint for one country does not accept it**, for example `^\+44\d{10}$`. In a
  `NOT NULL` column the plan then writes random numbers of that country. They can be
  somebody's, so the scan refuses the copy. Use the general form in the constraint.
- **A column that has a constraint and can be empty becomes empty**, unless a rule of
  your own names `phone` for it.
- **Fewer than 5 digits** are an extension or a part of a number. They only become
  other digits.
- **A phone number in an integer column** cannot start with 000. It becomes another
  number with as many digits, which can be somebody's. Keep phone numbers as text.
- If your own data has a number that starts with `+1000`, the scan accepts it. Written
  like that, it reaches nobody. But an Egyptian mobile number that has a `+` and lacks
  its country code can look the same, such as `+1000123456` for `010 0012 3456`.

**A running environment keeps its older copy.** A made up number in it can be
somebody's real number, and the scan does not see it when it has spaces or no `+`.
Run `af golden refresh` once after the update. Every phone number in the copy then
changes one time. When a project has more than one database, refresh all of them, so
that the same number matches between them.

## Supabase projects

Built in rules cover Supabase's own schemas. They mask `auth.users.email`,
`auth.users.phone` and `auth.users.raw_user_meta_data`. They keep what sign in
needs:

- `aud`, `role`, `instance_id` and `raw_app_meta_data` in `auth.users`
- `auth.identities.provider`
- `storage.buckets.name`, `storage.buckets_analytics.name` and
  `vault.secrets.name`

These migration tables are left alone, because they hold no production data:
`auth.schema_migrations`, `storage.migrations`, `realtime.schema_migrations`,
`supabase_migrations.schema_migrations`, `supabase_migrations.seed_files` and
`supabase_functions.migrations`.

A Supabase copy brings rows from `auth.users` and `auth.identities` only. Other
tables in `auth`, `storage` and `realtime` are left alone as long as they did not
change while the copy was made. If one changed or cannot be read, its rules apply.
`af mask plan` cannot check this ahead of time, and says so.

## More than one store

If you also use ClickHouse or MySQL, one person must mask to the same value in
every database, or joins between them break. One `masking.yaml` covers every store.
Write `type` as the Postgres name: `type: text` also matches a ClickHouse `String`.
See [datastores](/docs/providers/datastores) for how each store is copied.

Give each store a read only connection string:

```yaml
database:
  source_url_env: PRODUCTION_DATABASE_URL

datastores:
  - name: events
    engine: clickhouse
    stance: golden
    source_url_env: CLICKHOUSE_URL
```

Then compare them:

```
af mask crossstore
```

```
identical  4 of 4 join keys across primary and events
```

This reads table definitions and no rows, so you can point it at production. It
masks made up values through both sides and compares the results. Below 100
percent, look for one of these:

- One side is masked and the other is copied unchanged.
- The two sides use different transforms.
- The two sides use different links.

A common case is JSON stored as `jsonb` on one side and `String` on the other:

```yaml
  - table: "*"
    column: properties
    type: text
    transform: empty_json
    why: "the analytics store keeps this JSON in a String"
```

| Result | Exit code |
| --- | --- |
| Every shared column matches | `0` |
| A shared column differs (`AF-MSK-014`) | `7` |
| A store could not be read, or there was nothing to compare (`AF-MSK-015`) | `1` |

Limits:

- For ClickHouse, use the HTTP URL. The native port is refused.
- ClickHouse views and `Distributed` tables are not compared. The report names what
  it left out.
- A ClickHouse table with no sorting key cannot be masked, so the plan refuses it.
- You cannot exempt a pair of columns.

Related: [transforms](/docs/reference/transforms),
[masked copies](/docs/concepts/goldens), [the scan](/docs/concepts/verification).
