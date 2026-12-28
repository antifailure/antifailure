---
title: The personal data scan
description: Antifailure scans each masked copy for personal data and secrets, and refuses to use a copy that has any.
sidebar:
  order: 3
---

After masking, Antifailure scans the copy of your database for data that still
looks real. If it finds any, the copy is not published and no environment can use
it. This catches the column you forgot to mask.

```
copy ──> mask ──> scan ──> signed scan report ──> masked copy
                    │
                    └── anything found: nothing is published
```

The scan runs in every `af golden refresh` and `af golden pull`. You can also run
it yourself:

```sh
af mask verify          # scan this environment's database
af golden verify <ver>  # scan an existing masked copy again
```

## What it looks for

The scan reads up to 2,000 rows from each column and looks for:

- email addresses and routable IP addresses
- phone numbers with a `+` and a country code. Another format is only found when the
  same value also has a word such as `phone` in it. Numbers that start with `+1000`
  are made up and pass, see [phone numbers](/docs/concepts/masking#phone-numbers)
- payment card numbers, IBANs and United States social security numbers
- private keys, JSON Web Tokens, and credentials with a known provider prefix
- Stripe identifiers such as `cus_`, `sub_`, `in_`, `pm_` and `price_`

In a column that keeps your real values it also looks for names of people and street
addresses, see [below](#columns-that-keep-your-real-values).

A Stripe identifier is not a secret, but it points to one real customer. Mask it
with `prefixed_id`, which the scan accepts.

## When it finds something

```
AF-MSK-002 The scan of the database copy found data matching payment-card in
public.orders.notes.
  Next: Add a masking rule for public.orders.notes, then run 'af golden
  refresh'. The value itself is never printed.
```

The value is never printed or logged. Add a rule and refresh:

```yaml
# masking.yaml
rules:
  - table: orders
    column: notes
    transform: free_text
    why: "customers paste anything into this field"
```

**There is no setting to ignore one of these findings.** A `preserve` rule copies the column
unchanged, and the scan still reads it, so the same value fails again. If the
finding is a false alarm, mask the column with a transform that keeps the shape
your app needs. See [transforms](/docs/reference/transforms).

## Columns that keep your real values

A column keeps its real values when a `preserve` rule says so. Masking does not touch
it, so the scan reads all of its text and not only 2,000 rows. It stops after five
seconds for each table. MySQL and ClickHouse are read up to 100,000 values for each
column. The scan judges the column by its name, by how many different values it has, and
by what they look like. It also looks inside JSON and lists.

| The column holds | What happens |
| --- | --- |
| names of people or street addresses | The copy is refused |
| text that people wrote, with or without names in it | The column is listed as "kept as it is" |
| states, country codes, product names, ids | Nothing is said |

A name can belong to somebody who is not your customer, such as the composer of a song.
The refusal then holds the rule that keeps this column. Put it first in your masking rules,
above the others, because a rule for many columns can win against one that stands below it:

```
public.track.composer still holds your real values, and 90 of 90 look like names of people.
If they are not your customers, add this as the first rule in your masking rules:
- {table: "public.track", column: "composer", transform: preserve, why: "holds nothing about our customers"}
```

A rule for exactly this column is your answer. The next refresh passes and lists the
column. A rule with `*`, or one without a table, is no answer.

E-mail addresses, card numbers, phone numbers and keys refuse the copy when they are in
the first 2,000 values, as in any other column. The ones further on are listed with their
kind and how many there are.

A column is also listed when the scan did not read all of it, for example because the time
was up, because its values are lists inside lists, or because it holds bytes. The list
says how many values were read.

A login made of a name, such as `jane.roe`, does not count as a name. Names in a script
other than the Latin one are found by the name of the column.

## Columns it cannot read

The scan reads text, JSON and XML directly. It reads arrays, enums and extension
types as text, and decodes `bytea` as UTF-8 where it can. It skips numbers, times,
booleans and generated identifiers.

Any other column is listed in the result:

```
✓ clean  231 columns across 55 tables, 6111 rows sampled
  ! public.provider_keys.ciphertext: 4 of 4 sampled values are binary rather than text and could not be read (masked by its rule)
  0 columns copied unchanged with no rule.
```

The scan fails when it cannot read a column, no rule covers it, and its name
suggests a secret:

```
AF-MSK-013 public.sso_connection_secrets.sp_private_key (bytea) may hold a
secret, judging by its name. The scan could not read it and no masking rule
covers it.
  Next: Add a rule for public.sso_connection_secrets.sp_private_key to
  masking.yaml, either nullify or hash_hex. Then run 'af golden refresh'.
```

The words it checks in table and column names are `secret`, `key`, `token`,
`private`, `ciphertext`, `password` and `credential`. Any rule on the column turns
the failure into a note.

The last line of the result counts columns that were copied unchanged because no
rule covers them. `af golden list` shows the same count. Check those columns
first.

## Places outside your tables

The scan also reads materialized views and large objects. It fails when the copy has a foreign server, a subscription or the
`dblink` extension, because the copy could reach another database through it.

It names the parts of your schema that hold what looks like real data. That is a
warning, because masking does not change a schema.

At the end it says what it did not look at. That is always the database's own files,
where rows that masking replaced can still stand, the server's log, the names of
your schemas, tables and columns, and the statistics of the planner. Masking takes
those again from the masked rows, or stops. A table that the role may not read is on that list
too, and so is an extension that can act outside the database, such as `pg_net` or
`pg_cron`.

## A copy with no scan cannot be used

`af up` only uses a copy that carries a scan report. Asking a hosted provider for
a copy that was never scanned fails:

```
AF-MSK-001 The database copy gv_20260826120000_a1b2c3d4 has no valid report that
it passed the scan for personal data, so no app copy can use it.
  Next: Run 'af golden verify gv_20260826120000_a1b2c3d4' to scan it.
```

**`af golden verify` does not withdraw a copy.** If a later scan of a published
copy fails, the command reports it and exits with an error, but new environments
can still use that copy. Fix the rule and run `af golden refresh`. The new version
is used from then on.

## The scan report

The report is stored with the copy. It records the
version of the scanner, a hash of the masking rules, the rows and columns scanned,
the columns it could not read, the columns copied with no rule, and what it found.

With the Neon provider you can read it in the branch:

```sql
SELECT version, rules_hash, created_at, attestation FROM _antifailure.golden;
```

The report is signed, and `af fidelity` checks the signature. The signature proves
that the report did not change after it was signed. It does not prove who signed
it, because each report carries its own key.

Related: [masking](/docs/concepts/masking), [masked copies](/docs/concepts/goldens).
