# fixed

A golden's verification failed about one run in fifty with "still holds payment-card" on an id column that held UUIDs.

The payment-card detector accepted digits joined by hyphens in any grouping. A remapped UUID whose first three groups happened to be digits, sixteen of them, passing the Luhn check with a real issuer prefix, was read as a card, and nothing the owner of the data could do would stop it: a few thousand UUID rows failed it about one time in fifty, more with more rows. A token with a UUID's whole shape (8-4-4-4-12 hex digits with hyphens) is now set aside before card digits are looked for, and a uuid typed column is never read; every other grouping of digits (8-8, 6-10, 4-12, mixed separators) is still read as a card, because the verifier is the last line that catches unmasked data. Real cards, in a text column or in a sentence, are still found.
