# security

A text column that cannot hold null, and that no masking rule names, was copied into
the masked copy as production had it. `af mask plan` said so in one line and nothing
stopped it. In a Django application that was the session data, the log messages and
the customer numbers. A project whose `masking.yaml` came from `af mask init` was not
affected, because that file has a rule for each of these columns.

Text that no rule names is now replaced or emptied, whatever its type: `varchar`,
`citext`, JSON, `hstore`, `bytea`, lists, and domains over them. If there is no safe
replacement, the plan names the column and refuses to run. Migration names in a
migration tool's own table are kept.

**Your app may stop working on the masked copy** if it needs a real value in such a
column, for example a status. The report then lists the columns that were replaced. To
keep one that holds nothing about a person:

    af mask decide public.orders.status preserve --why "a fixed list of states"

Masked copies made before this still hold the old text. `af` no longer uses them and
says so. Run `af golden refresh`, then `af golden gc --keep 1 --yes` to delete the old
ones.
