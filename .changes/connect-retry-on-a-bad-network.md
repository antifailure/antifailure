# fixed

Through Supabase's pooler on a slow network `af up` failed twice with "connection reset by peer" and "write startup message: write failed: EOF" on every address, with no retry, and the readiness check gave all addresses of a host one shared five second budget.

Now a connection is tried up to four times, each address gets 10 seconds growing by half each attempt up to 30, with doubling backoff and jitter between tries. Read only queries are repeated after a reset and a statement that writes never is. The error says how many attempts were made and to which addresses.

The pgurl, neon, xata and dblab providers still connect once.