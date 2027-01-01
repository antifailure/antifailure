---
title: invalid base64 end sequence
description: The base64 text lost its equals signs, or it is the variant for web addresses with - and _. How to repair both, for example for a JWT.
message: invalid base64 end sequence | invalid symbol "%s" found while decoding base64 sequence
kind: data
related: invalid-hexadecimal-digit, invalid-byte-sequence-for-encoding-utf8
---
**The text is not complete base64. Most often it is base64url, the form for web addresses, which leaves the `=` at the end out and
uses `-` and `_`.** Swap the two signs back and fill up with `=`.

A JWT is made of such parts. This is the middle one of a token:

```sql fails
SELECT decode('eyJzdWIiOiI0MjEifQ', 'base64');
```

```sql works
SELECT convert_from(decode(rpad('eyJzdWIiOiI0MjEifQ', 20, '='), 'base64'), 'UTF8');
```

The length has to be a multiple of four, and 18 characters become 20. With one of the two other signs in the text, you get the
second message:

```sql fails
SELECT decode('Pz8_Pj4-', 'base64');
```

## A function for both

```sql works
CREATE FUNCTION from_base64url(value text) RETURNS bytea LANGUAGE sql IMMUTABLE STRICT AS $$
  SELECT decode(rpad(translate(value, '-_', '+/'), (length(value) + 3) / 4 * 4, '='), 'base64')
$$;
SELECT convert_from(from_base64url('eyJzdWIiOiI0MjEifQ'), 'UTF8') AS token, from_base64url('Pz8_Pj4-') AS signs;
```

From Postgres 19 on, `decode` knows this form by its name, and you do not need the function:

```sql works from=19
SELECT convert_from(decode('eyJzdWIiOiI0MjEifQ', 'base64url'), 'UTF8') AS token;
```

## Other reasons

- An image from a web page starts with `data:image/png;base64,`. Cut everything up to the comma.
- A plus sign that travelled in a web address became a space. Postgres skips spaces, so the text is too short afterwards.
- The column was too small, and somebody cut the text to make it fit.

Reading a token is not checking it. Anybody can write a middle part, and only the signature shows that it is real.
