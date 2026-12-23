# fixed

A workflow could pass on a broken page. An expectation was met when two thirds
of its words were somewhere on the page, so "The order is not cancelled" passed
on a page that said "Cancelled", "The total is 40 dollars" passed on "Total 400
dollars", and "The order is shipped" passed on "Not shipped yet".

An expectation without quotes now passes only when the page says it: the phrase
itself with nothing beside it that denies it, or one line made of the same words
in the same order. Everything else is `unverified`, and the report names the
sentence and asks for the exact text in double quotes. A number or a "not" in
the sentence has to be in that line too.

**Some workflows that passed will now be `unverified`.** None becomes a failure
because of this change. To get the pass back, put the text the page should show
in double quotes. A quoted expectation is read exactly as before.
