# security

The verifier printed the first and last character of a real value that failed it.

A finding carried a redacted excerpt of the value (`a********d`), so a report attached to a pull request showed one character at each end of somebody's data. A finding now says only the table, the column, the kind of pattern that matched ("looks like an email address") and how many sampled rows matched, and nothing is derived from the value. A canary test scans values shaped like an address, a card and a key and searches every rendering, the JSON included, for any part of them. A text list is read as its text literal, so an address inside one is found too.
