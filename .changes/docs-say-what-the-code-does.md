# fixed

Pages in the documentation described things Antifailure does not do.

The invariants page said a rule is asked while the workflows run. It is asked after them, so data that is wrong for a moment and correct again is not reported. The datastores page said a store that is `empty`, `derived` or `topics_only` is not started. Your service starts, the rebuild command runs, and the Kafka topics are created. The exploration page said the same seed always finds the same things. The path repeats when the app answers the same way, and findings about slowness can differ between runs.
