---
title: time zone "Berlin" not recognized
description: Postgres wants a name such as Europe/Berlin. How to find the right one, and why IST and UTC+2 are accepted but do not mean what you think.
message: time zone "%s" not recognized
kind: query
related: invalid-input-syntax-for-type-timestamp, unit-not-recognized-for-type, invalid-value-for-parameter
---
**Postgres does not know this name. Zones are called after a region and a city, such as `Europe/Berlin`.** Look the name up in
`pg_timezone_names`, and store that name and not a short form.

```sql setup
SET timezone = 'UTC';
```

```sql fails
SELECT timestamptz '2026-07-01 12:00+00' AT TIME ZONE 'Berlin';
```

```sql works
SELECT name FROM pg_timezone_names WHERE name ILIKE '%berlin%';
```

```sql works
SELECT timestamptz '2026-07-01 12:00+00' AT TIME ZONE 'Europe/Berlin' AS summer,
       timestamptz '2026-01-01 12:00+00' AT TIME ZONE 'Europe/Berlin' AS winter;
```

The name knows about summer and winter. A fixed distance such as `+01` does not.

## Names that work and are wrong

Short forms are the real trap, because they give no error. `IST` is used in India, Ireland and Israel, and here Postgres takes Israel. For India, you get a time that is three and a half hours off:

```sql works
SELECT timestamptz '2026-01-01 12:00+00' AT TIME ZONE 'IST' AS ist,
       timestamptz '2026-01-01 12:00+00' AT TIME ZONE 'Asia/Kolkata' AS kolkata;
```

From Postgres 18 on, a short form is first looked up in the zone of the session. With `timezone` set to `Asia/Kolkata`, `IST` then means
India. On older versions it is still Israel, so the same query can give two answers.

`UTC+2` is read in the old way of POSIX, where plus means west of Greenwich. So it is two hours behind and not ahead:

```sql works
SELECT timestamptz '2026-01-01 12:00+00' AT TIME ZONE 'UTC+2' AS utc_plus_2;
```

## Zones that users choose

Browsers give the right kind of name with `Intl.DateTimeFormat().resolvedOptions().timeZone`. Check it once when you save
it, and not in every report:

```sql works
SELECT EXISTS (SELECT FROM pg_timezone_names WHERE name = 'Mars/Olympus') AS known;
```

`SET timezone` with a wrong name gives another message, `invalid value for parameter "TimeZone"`.
