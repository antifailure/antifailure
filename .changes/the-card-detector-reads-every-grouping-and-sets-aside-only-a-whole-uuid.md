# security

The payment-card detector reads digits in every grouping again, and sets aside only a token with a whole UUID's shape.

An earlier change restricted card detection to the groupings a card is usually written in, which would have missed 8-8, 6-10, 4-12 and mixed-separator numbers in free text. The verifier is the last line that catches unmasked data, so it now accepts any grouping of digits joined by spaces or hyphens, and skips only a token with the whole 8-4-4-4-12 hex shape of a UUID (plain, braced, quoted or after `urn:uuid:`).
