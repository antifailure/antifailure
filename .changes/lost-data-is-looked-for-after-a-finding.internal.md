# internal

One finding about a page no longer keeps dogfood from looking for lost data.

When `af ci` found anything, the comparison of the data with the last version and
the load scenarios were left out. So a card that moved hid a migration that lost
rows. They now run whenever `af ci` reached a verdict, and are left out only when
it broke.
