# fixed

`af down` asked a hosted datastore provider to destroy a branch by the environment id alone.

Teardown gave each datastore provider only the environment id, so a provider that cannot find a branch without its own reference answered success and left the branch running. It now reads the reference from the run journal, as the database teardown does since the Supabase fix.
