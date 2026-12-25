# fixed

A workflow could pass on a broken page. An expectation was met when two thirds
of its words were somewhere on the page, so "The order is not cancelled" passed
on a page that said "Cancelled", and "The order is shipped" passed on "Not
shipped yet".

**What changes for you, if you have no model key.** Most expectations without
double quotes now end as `unverified` where they used to pass, also on a page that
is fine. A line without quotes only holds when one whole line or cell of the page
says it and nothing else. A single word never does. When every workflow ends as
`unverified`, the run is not a pass.

**What to do.** Put the text your page shows in double quotes, for example
`'"Order 12 Shipped"'`. The report names each line that nothing settled, and gives
you the text to paste when the page has it. Check it first. Expectations in
double quotes are read exactly as before.

If the page shows an error that was not there before the last step, a sentence it
does not say now fails the workflow. An error that was there before does not.
