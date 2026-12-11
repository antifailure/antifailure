# security

A failure while the runner asked the engine for a sign in code or a session could put the code or the session tokens into the run's report.

The runner parsed the engine's JSON output without guarding it, and a parse error quotes a slice of its input, which here is a code, an access token or a refresh token; an engine process failure carries the command line and its output too. Every read of engine output in the runner now throws one fixed sentence, with no parser message and no cause, and a sign in step shows an engine error's text only when it is one of those fixed sentences or the inbox timeout, otherwise "The environment could not make the sign in for <persona>." A canary token in a truncated bundle appears in no message or step detail.
