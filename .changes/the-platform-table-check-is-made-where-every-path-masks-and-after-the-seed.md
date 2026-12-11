# security

The comparison that decides whether a platform table holds production rows is now made by every masking path, after the seed, and catches rows replaced one for one.

The first version of the comparison ran in the refresh path's closure only, taken before the seed ran, so a seed could write into a table the rules then left alone, and the seeded-golden path made no comparison at all. The provider now hands over a fingerprint taken before anything is written to the candidate, and masking itself compares it with the tables as they are when masking starts; with no fingerprint, or one that cannot be read, no table is exempt. A partitioned table is fingerprinted leaf by leaf, so rows replaced one for one, or updated in place, read as changed.
