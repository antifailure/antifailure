# security

`af` keeps a list of every secret an environment resolves, so that anything it
prints can have them removed. The orchestrator kept one list and the command
that writes the report kept another, and nothing the first learned reached the
second. Reports were still redacted by shape, which catches a token that looks
like one. A password that looks like a word, quoted back in a provider's error,
was published in the pull request comment as it was. There is one list now.
