---
title: Transform reference
description: Every masking transform, what it replaces a value with, and what it keeps.
sidebar:
  order: 4
---

Every transform available to a masking rule. The table is generated from the
registry in `engine/internal/masking/transform.go`, so a transform that exists
and is not listed here fails the build.

The **unique** column matters more than it looks. A transform that does not
preserve uniqueness cannot be used on a column with a unique constraint: the
masked values collide and the update fails partway. `af mask plan` catches that
before anything runs.

<!-- transforms:start -->
| Transform | Unique | What it does |
| --- | --- | --- |
| `address` | no | Replaces a street address with a synthetic one of a similar shape. |
| `city` | no | Replaces a city with a synthetic one. |
| `company` | no | Replaces a company name with a synthetic one that reads as a company. |
| `credit_card` | no | Replaces a card number with a Luhn valid test number, so a payment form still validates it and no real card is ever present. |
| `date_shift` | no | Moves a date or timestamp by a deterministic offset of up to a year, keeping its format and its time of day. |
| `domain` | yes | Replaces a domain name with a unique synthetic one under example.test, which is reserved and can never resolve. It keeps the shape a domain check expects: lower case, dotted, no leading or trailing hyphen. |
| `email` | yes | Replaces an address with a unique synthetic one at example.test, which is reserved and can never receive mail. |
| `empty_json` | no | Replaces a JSON value with an empty one of the same kind, an object or an array. A bare null stays. This is what empties a JSON column that cannot hold null, which nullify cannot do. |
| `empty_list` | no | Replaces a list or a map with an empty one, for a list whose elements each: cannot rewrite. |
| `empty_string` | no | Sets the column to an empty string. For a string column an application reads as never null, where nullify would break the reader and a hash would keep a value that is not needed. |
| `first_name` | no | Replaces a given name with a synthetic one. |
| `free_text` | no | Replaces prose with synthetic prose of the same length, so a layout built for three paragraphs still gets three paragraphs. |
| `hash_hex` | yes | Replaces a value with a keyed hash of the same length. Equality is preserved and nothing else is. |
| `int_fpe` | no | Replaces an integer with a different one of the same digit count and sign, so range checks and column widths still hold. |
| `ip` | no | Replaces an IP address with one from a documentation range reserved by RFC 5737, which can never route anywhere. |
| `last_name` | no | Replaces a family name with a synthetic one. |
| `name` | no | Replaces a person's name with a synthetic one of a similar shape, keeping the number of parts. |
| `nullify` | no | Sets every row to NULL. Use this to empty a column that allows NULL. |
| `numeric_noise` | no | Moves a number by up to ten percent, keeping its sign, scale, and decimal places, so totals stay the right order of magnitude. |
| `phone` | no | Replaces the digits of each phone number in the value, keeping the length and the punctuation. A number with a country code becomes one that starts with 1000, any other one starts with 000, and nobody can have either. Fewer than five digits only become other digits. Words beside the number are replaced too, except the ones that say what it is: ext, extn, extension, x, tel, sms, whatsapp, fax, mobile, sip, rcs, client, messenger, unknown and anonymous. |
| `postcode` | no | Rewrites a postal code in place, keeping letters as letters and digits as digits so the country's format still validates. |
| `prefixed_id` | yes | Replaces a third party identifier such as cus_ABC123 with one of the same length and prefix, the body being a keyed hash in lowercase hex. Equality and joins survive; the real account it pointed at does not. |
| `preserve` | yes | Leaves the value unchanged. Use it to record that a column was reviewed and found safe, rather than leaving it out. |
| `region` | no | Replaces a state or subdivision code with a synthetic two letter one. For a column holding the full name of a region, use city or nullify instead. |
| `repository` | yes | Replaces an owner/name repository reference with synthetic handles for both halves, the owner masking identically to a username column that shares its link. |
| `string_fpe` | no | Replaces a string with one of the same length, keeping digits as digits and letters as letters of the same alphabet so a format check still matches. |
| `string_remap` | yes | Replaces every letter and digit of a string with another of the same kind, so a unique column stays unique. A string of up to about 12 characters becomes 16 letters, because a short one could meet a value that is already there. So does one whose punctuation makes it read as an email address or a card number. |
| `url` | no | Uses a host under example.test with the original scheme if recognized, or https otherwise. |
| `username` | yes | Replaces a handle with a unique synthetic one made of a word and a number. |
| `uuid_remap` | yes | Maps a UUID to a different valid UUID. Columns that share a link map identically, so foreign keys still join. |
<!-- transforms:end -->

## Check constraints

A transform has to satisfy the constraints the column already has. `af mask
plan` runs each rule's transform on values sampled from the column and asks the
database whether the column's CHECK constraints accept what it wrote, and a rule
whose output is rejected stops the plan. Here `string_fpe` was given a status
column limited to three words:

```
Problems
  fail public.orders.status: the rule's transform string_fpe writes values the CHECK constraint orders_status_known (CHECK ((status = ANY (ARRAY['new'::text, 'paid'::text, 'shipped'::text])))) rejects (1 of 1 sampled values). Change the transform, or keep the column with preserve.

This plan will not be run. A masking run that fails partway leaves a table
neither real nor safe, and you cannot tell which rows are which.
AF-MSK-010 Masking could not run: public.orders.status: the rule's transform
           string_fpe writes values the CHECK constraint orders_status_known
           (CHECK ((status = ANY (ARRAY['new'::text,
           'paid'::text, 'shipped'::text])))) rejects (1 of 1 sampled values).
           Change the transform, or keep the column with preserve.
  Next: Fix each problem listed above. Give the column a rule that preserves it,
        or change the table so masking can address a row in it. Once 'af up' has
        created an app copy, 'af mask plan' shows what happens to every column.
  More: https://antifailure.dev/docs/concepts/masking
```

The sampled values are counted and never printed. When the plan cannot test a
constraint it refuses the rule all the same and says so, and `satisfies_checks:
true` on the rule is how you record that you confirmed its output passes.

`numeric_noise` keeps a number's sign and scale and will satisfy most range
checks. `int_fpe` keeps the digit count and sign. A check constraint that
encodes a business rule, such as a status being one of five strings, needs
`preserve` rather than a transform: there is no synthetic value that satisfies
it and is not the original.

## Choosing one

The question is what a test depends on.

A form that validates a card number needs `credit_card`, which produces a Luhn
valid test number. A layout built for three paragraphs needs `free_text`, which
produces three paragraphs. A report that sums a column needs `numeric_noise`,
which keeps totals the right order of magnitude, rather than `int_fpe`, which
does not.

For Postgres text that looks like codes, the plan can use
`string_remap:shape`. It scrambles letters and digits. You can still see the
length, the punctuation and which rows are equal. NULL and empty strings
stay as they are. The [masking plan](/docs/concepts/masking#columns-with-no-rule)
explains when a different replacement applies. A saved rule for this
transform still needs a fresh sample. A column with only a few different
values can reveal the answers through their frequency.

To empty a nullable column, set `transform: nullify` in its rule. For a
`NOT NULL` text column, `empty_string` writes an empty string if the constraints
allow it. For JSON without a rule, `empty_json` writes an empty object or
array. A JSON null stays null.

## Uniqueness

`af mask plan` refuses a transform that does not preserve uniqueness on a column
that a unique constraint or index covers on its own, before anything runs. Here `name` was given
`users.email`:

```
Problems
  fail public.users.email: name does not preserve uniqueness and this column has a unique constraint, so the update would fail partway through and leave the table half masked

This plan will not be run. A masking run that fails partway leaves a table
neither real nor safe, and you cannot tell which rows are which.
AF-MSK-010 Masking could not run: public.users.email: name does not preserve
           uniqueness and this column has a unique constraint, so the update
           would fail partway through and leave the table half masked
  Next: Fix each problem listed above. Give the column a rule that preserves it,
        or change the table so masking can address a row in it. Once 'af up' has
        created an app copy, 'af mask plan' shows what happens to every column.
  More: https://antifailure.dev/docs/concepts/masking
```

<!-- unique:start -->
`domain`, `email`, `hash_hex`, `prefixed_id`, `preserve`, `repository`, `string_remap`, `username` and `uuid_remap` preserve uniqueness.
<!-- unique:end -->

`name`, `city`, `company` and the rest do not, because two people can share a
name and pretending otherwise would mean generating increasingly unlikely ones
to satisfy a constraint the data never had.

The format preserving pair are the ones worth saying twice, because they read
like they should be safe here and are not. `string_fpe` keeps a value's length
and character classes, and `int_fpe` keeps a number's digit count and sign, so
in both cases two different inputs of the same shape can land on the same
output. Keeping a value's shape says nothing about keeping values apart.

This paragraph said otherwise about both of them, one at a time. It is checked
against the registry now, by the same test that generates the table above it,
because the table was right the whole time and sitting directly above the
sentence contradicting it.

No transform gives an integer primary key a new number. Keep the key, and
every column that points at it, with `preserve`. The number says nothing about
the person on its own, but anyone who can read production can look it up there.
For a key of type `uuid`, `uuid_remap` writes a new one.

When a value is a JSON object or list, `phone`, `string_fpe` and `postcode` change the
text and the numbers inside it, and it stays valid JSON. `null`, `true` and `false` stay.
A text inside gets the replacement it has in a column of its own, with one exception: with
`string_fpe` and `postcode`, a phone number inside JSON gets the made-up digits of the
`phone` rule. A number that JSON writes without quotes can also come out different, because
JSON allows no 0 at the start. So a made-up phone number written like that does not start
with 000.
A key can be the name of a person, so a key stays only when it is made of common words for
fields, such as `home`, `country_code` or `line1`. Any other key is replaced too, and then
your app may not be able to read the column. `af golden refresh` names each column where
that happened and says how many keys it was. If they are names of fields, add
`keep_keys: true` to the rule of that column. If it has no rule yet, the message holds one:
add it as the first rule in your masking rules. The values are still masked.

`string_remap` keeps the shape of many longer values. Their length, spaces
and punctuation can make a typical name or address recognizable. Use a
specific rule for personal data. Short values can become 16 letters.
The transform can also change
the format of a value that looks like an address or card number. Use
`af mask plan` to see which replacement the copy will use.

## Array transforms

`each:<transform>` applies a transform to every element of a text array. The
inner transform is called with the same seeding as the scalar case, so a link
shared with a scalar column keeps joins intact. The array length and null
elements are preserved. Nested arrays and arrays with explicit bounds are not
supported and produce an error at execution time. `af mask init` drafts an
each: rule when an array column's name matches a built in rule and the plan
reports the column it does not rewrite.

## Determinism

Every transform is keyed. The key is generated once and kept, so the same input
maps to the same output within a golden and across refreshes: that is what makes
`link` work and two goldens comparable. The key stays inside the boundary the
golden is built in.

Related: [masking](/docs/concepts/masking), [verification](/docs/concepts/verification).
