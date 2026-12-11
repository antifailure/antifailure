# fixed

`af down` printed "removed the database branch" while the paid Supabase branch kept running.

Teardown asked the provider to remove a branch given only the environment id, and the Supabase provider returned at once for a branch with no provider reference. It now takes the reference from the run journal, finds the branch by the environment's name when there is none, and checks the branch is no longer listed before it says removed. A branch still listed after the delete is reported as pending, with a reason, instead of as removed.
