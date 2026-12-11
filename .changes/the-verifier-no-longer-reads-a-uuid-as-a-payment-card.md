# fixed

A golden's verification failed about one run in fifty with "still holds payment-card" on an id column that held UUIDs.

The payment-card detector accepted digits joined by hyphens in any grouping. A remapped UUID whose first three groups happened to be digits, sixteen of them, passing the Luhn check with a real issuer prefix, was read as a card, and nothing the owner of the data could do would stop it: a few thousand UUID rows failed it about one time in fifty, more with more rows. Digits joined by hyphens or spaces now count only in the groupings a card is written in (together, in fours, or the 4 6 5 and 4 6 4 layouts), so a UUID's 8 4 4 is never one. Real cards, in a text column or in a sentence, are still found.
