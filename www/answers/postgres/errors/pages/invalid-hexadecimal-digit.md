---
title: invalid hexadecimal digit: "x"
description: decode and bytea read pairs of 0 to 9 and a to f, without 0x in front. How to clean the text, and why a wrong bytea value has two messages.
message: invalid hexadecimal digit: "%s" | invalid hexadecimal data: odd number of digits | invalid input syntax for type bytea
kind: data
related: invalid-base64-end-sequence, invalid-byte-sequence-for-encoding-utf8, invalid-input-syntax-for-type-uuid
---
**The text should be bytes in hexadecimal form, and it holds a sign that does not belong there, or half a pair.** The usual sign is the
`x` of a `0x` in front. Take the first two characters off.

```sql fails
SELECT decode('0xdeadbeef', 'hex');
```

```sql works
SELECT decode(regexp_replace('0xdeadbeef', '^0x', ''), 'hex');
```

Spaces and line breaks are allowed between the bytes, but nothing else:

```sql works
SELECT decode('de ad be ef', 'hex');
```

## Half a byte

Two digits make a byte. If one is missing, a zero at the front was lost, for example because the value was a number on its
way:

```sql fails
SELECT decode('f00', 'hex');
```

```sql works
SELECT decode(lpad('f00', 4, '0'), 'hex');
```

Only add a zero if you know that this is the reason. If the text was cut at the end, you get other bytes than the
right ones.

## Text straight into a bytea column

There, the value starts with `\x`:

```sql setup
CREATE TABLE files (id integer PRIMARY KEY, content bytea);
```

```sql works
INSERT INTO files VALUES (1, '\xdeadbeef');
```

Without `\x`, Postgres reads the text as it stands, and a backslash in it starts an octal number. A Windows path is a good
way to find that out:

```sql fails
INSERT INTO files VALUES (2, 'C:\temp');
```

And without a backslash there is no error. The column then holds the letters and not the bytes that you meant:

```sql works
INSERT INTO files VALUES (3, 'deadbeef');
SELECT id, content, length(content) FROM files ORDER BY id;
```

For real files, pass the bytes as a parameter. The driver knows how to send them.
