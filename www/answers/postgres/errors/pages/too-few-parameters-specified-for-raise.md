---
title: too few parameters specified for RAISE
description: Each % in a RAISE message takes one value. Too few, too many, or a percent sign that should be printed. How to write each of them.
message: too few parameters specified for RAISE | too many parameters specified for RAISE
kind: query
related: too-few-arguments-for-format, control-reached-end-of-function-without-return
---
**The message in `RAISE` has more percent signs than there are values after it. Each `%` stands for one value.** Add the value, or write `%%` if you want to print a
percent sign.

```sql fails
DO $$
BEGIN
  RAISE NOTICE 'order % of user % is paid', 42;
END $$;
```

```sql works
DO $$
BEGIN
  RAISE NOTICE 'order % of user % is paid', 42, 'ada';
  RAISE NOTICE 'a discount of 10%%';
END $$;
```

## Not the same as format()

Here, `%` stands alone. If you write `%s`, as in `format` or in C, the value is put in and the letter stays:

```sql works
DO $$
BEGIN
  RAISE NOTICE 'user %s', 'ada';
END $$;
```

A counting mistake is the same in the other direction. In `format`, too many values are fine. Here they are not:

```sql fails
DO $$
BEGIN
  RAISE NOTICE 'done', 42;
END $$;
```

## It is found early

Postgres counts when it reads the function, and not when the line runs. So `CREATE FUNCTION` already refuses it, and you do not need to test
every branch for this one:

```sql fails
CREATE FUNCTION pay(id integer) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
  IF false THEN
    RAISE EXCEPTION 'order % not found';
  END IF;
END $$;
```

## Messages for an app

If the app should react to the error, do not make it read the text. Give the error a code and a hint:

```sql works
CREATE FUNCTION pay(id integer) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION 'order % not found', id USING ERRCODE = 'no_data_found', HINT = 'Check the number of the order.';
END $$;
```
