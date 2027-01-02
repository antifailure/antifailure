# One click should save one order

From the repository root, with Go 1.26, Node 24, Git and Docker running:

```sh
sh examples/checkout/run.sh duplicate
```

The demo installs the browser and any missing test dependencies. Chromium clicks
**Place order** once. The page says **Order confirmed**. Look for “saved 2 orders
instead of one” in the output. The test passes only if the checkout report rejects
that change.

Use a clean checkout. The report names the commit that supplied the demo.
If the demo or its code has uncommitted changes, the run stops rather than
putting the wrong commit on a report.

To try it yourself, run `sh examples/checkout/run.sh manual`. Open the printed
local link and click **Place order** once within three minutes. The page shows
the confirmation, then the server stops. Check the terminal for the two saved
orders. **PASS means the test caught the bug. Checkout is still broken.**

When the script exits, it removes its Postgres container and the temporary
volume holding its data. The reports stay in the printed folder.

Run `sh examples/checkout/run.sh` for the full comparison. The command prints
the folder where it saves each report. It starts one temporary Postgres server
and runs these cases five times each, with a new database each time:

| Case | Page | Database | Decision |
| --- | --- | --- | --- |
| Correct | Confirmed | One order | Ready |
| Duplicate | Confirmed | Two orders | Not ready |
| Failed database change | Not opened | Cannot require a value missing from an old order | Not ready |
| Cancellation | Stopped before the click | Not checked | No decision |

The demo uses the CLI's test provider for the app copy and migration comparison.
The migration case checks infrastructure changes in a temporary Git project,
not the infrastructure of the repository you ran the demo from.
It runs the page and SQL locally, not a hosted deployment. It also compares the
first report from each case and two saved examples (a missing confirmation and
an unavailable database) across terminal output, JSON, the GitHub comment
writer and the console reader. It does not post comments or sign in to the console.

## In your own app

Put the workflow and rule from [checks.yaml](checks.yaml) in the same
`antifailure.yaml` as your service and database. Use a test checkout ID that
starts with no orders. Replace the path, button, confirmation and SQL to match
your app. Run `af ci` on the change. The rule runs against the same database
after the tasks finish. It returns a row for **zero or multiple** orders, and
no rows for exactly one. A shared report keeps the result but hides row values.
