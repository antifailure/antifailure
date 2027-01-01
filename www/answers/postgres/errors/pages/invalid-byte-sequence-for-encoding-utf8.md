---
title: invalid byte sequence for encoding "UTF8": 0x00
description: The bytes are not UTF-8. 0x00 is a zero character that no text may hold, and others mostly mean that a file has an older encoding. Both with the fix.
message: invalid byte sequence for encoding "UTF8": %s | null character not permitted
kind: data
related: character-has-no-equivalent-in-encoding, unsupported-unicode-escape-sequence, invalid-hexadecimal-digit
---
**The number at the end tells you which of two problems you have. `0x00` is a zero character, which Postgres cannot store in text. Anything else mostly means that the
text is in another encoding than UTF-8.** Remove the zeros, or say which encoding the file has.

## Another encoding

An older program wrote this file. The é is one byte, `0xe9`, as in Latin 1. In UTF-8 it would be two:

```sql setup
CREATE TABLE cities (name text);
\! printf 'Orl\351ans\n' > /tmp/cities.txt
```

```sql fails
COPY cities FROM '/tmp/cities.txt';
```

Postgres shows the bytes that came next as well, because it expected them to belong together. Tell it what the file is:

```sql works
COPY cities FROM '/tmp/cities.txt' WITH (ENCODING 'LATIN1');
SELECT * FROM cities;
```

Files from a Windows program are often `WIN1252`. If you guess wrong between similar ones, there is no error, but some letters are wrong. So look at a few
names with accents afterwards.

A text that was cut after a number of bytes gives this error as well, if the cut went through the middle of a letter. Then cut by letters.

Do not remove the strange bytes with a tool. Then the error is gone, and so are the letters.

## Zero characters

```sql fails
SELECT E'Ada\x00';
```

```sql fails
SELECT 'Ada' || chr(0);
```

They come from fields of a fixed length, from binary files and from UTF-16 text that was read as if it were UTF-8. In that last case there is a zero after every
letter, and removing them is wrong. Read the file as UTF-16.

If they are just filling, take them out before you send the text. In SQL, you can do it as long as the value is still `bytea`:

```sql works
SELECT convert_from(replace(encode('\x41646100', 'escape'), '\000', '')::bytea, 'UTF8') AS name;
```

This is for plain filling. If the bytes can also hold a backslash, take the zeros out in the app.

A column of type `bytea` takes every byte, also zeros. If the content is not text, that is its place.
