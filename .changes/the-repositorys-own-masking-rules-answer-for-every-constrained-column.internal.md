# fixed

The Dogfood job failed at the masking plan because this repository's masking.yaml left twenty-one constrained columns undecided.

Since an unmatched column with a CHECK became a decision for a person, the plan refuses to run until each one has a rule. masking.yaml now decides them: fixed vocabularies are kept, and values that locate infrastructure, repositories or content use a transform probed against the CHECK. A drafted hash on a uuid column (a lease token) is replaced by null.
