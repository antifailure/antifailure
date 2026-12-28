# fixed

Many reports said "Could not tell if this is ready to merge" for changes that were fine.

Every check of the interface walked to its page the way the first look had found
it. Where that way began with something offered only once, such as "Skip for
now" on a welcome page, or with a menu that a phone folds away, the check gave up
and the report could not tell. On our own console 12 to 18 checks gave up in a
run for that reason. None does now.

A page with an address is opened by it, when it shows the same controls and
fields as before. A welcome box that is already gone counts as closed. A page
that only its own steps lead to is still walked to, and a control that is really
missing is still named.

The pages a change touches are now checked to the end before any other page is
begun. Whatever the time does not reach is still counted in the report.
