# fixed

AF-DB-019 showed the body of the function that failed to restore instead of the reason it failed.

pg_restore prints the error line and then the whole failing statement. The golden restore for Supabase kept the last six lines of that transcript, which were the function body. It now keeps the line that says `error:` and the SQLSTATE, and nothing of the statement, which can quote a row.
