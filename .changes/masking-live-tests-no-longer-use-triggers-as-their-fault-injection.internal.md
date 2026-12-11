# fixed

The live masking tests injected their stall, failure and write detection with triggers, which the masking run now disables, so they stopped testing what they claimed to.

The interrupted run test and the resume after a failure now use a stored generated column that sleeps or raises once the row's email is rewritten, the preserved column test uses an owner role with no update right on the preserved columns, and the mask events test uses the same generated column. These run against a scratch Postgres through AF_MASKING_TEST_PG when there is no Docker.
