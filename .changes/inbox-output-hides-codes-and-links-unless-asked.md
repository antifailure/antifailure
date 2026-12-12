# security

`af inbox list`, `get` and `wait` printed the start of every sign in code, and `wait` printed the whole single use magic link, so they landed in CI logs.

All three now hide codes, links and message bodies by default, in text and in `-o json`, and say that a code or link exists, who it is for and how old it is. `--reveal` prints them, so a script that needs the value asks for it: `af inbox wait --persona owner -o json --reveal`, with its output kept out of logs.
