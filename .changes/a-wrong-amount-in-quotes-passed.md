# fixed

A workflow passed on a page that showed the wrong amount.

`The basket shows "Total 12.00"` was met on a page that said 15.00, and the report
said that every expectation was visible. Only a line quoted from its first to its
last character was taken exactly. Any other line was met by two thirds of its
words, and the amount could be the word that was missing.

Text in quotes now has to be on the page wherever it stands in the line, and not
inside a longer word or number. If it is missing, the workflow fails and says what
stands there instead. A number without quotes that is not on the page is never
taken as met: the line ends as unverified.

A line that says what should be missing, such as `The page does not show "Payment
failed"`, ends as unverified too, and the report says how to write it instead.

**A workflow that passed may fail or end as unverified now.** Look at the page
first: the line asks for something that is not there.
