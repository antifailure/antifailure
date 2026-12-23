# fixed

A pull request that changed nothing failed for defects of the interface that were there before.

When no page could be tied to a change, all of them counted as reached, also when the change was empty. Now an identical tree reaches no page, and the defects are warnings. This holds only when it is proven: the committed trees are equal, and nothing uncommitted or hidden from git differs, and in a pipeline the base is the branch that the pull request names. A run on the base branch itself is as before. A change that could not be read, as in a shallow checkout, excuses nothing, and the report now says that it was not read and why.
