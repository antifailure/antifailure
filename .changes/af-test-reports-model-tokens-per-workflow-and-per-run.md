# added

`af test` now reports what the model spent: input and output tokens and the number of calls, for each workflow and for the whole run, in the summary and in `-o json` as `usage`. A run that replays a recorded cassette says the numbers were replayed and not billed, and a call whose provider sent no usage figures is counted as unreported rather than as free.
