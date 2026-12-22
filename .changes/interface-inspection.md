# added

A page passed when the right words were on it. An application built with fifteen
interface defects in it passed on all fifteen, and still passed with every
request behind it failing.

`af test` and `af ci` inspect the interface now, with nothing to write or turn
on. They start at the pages a change reaches, map every flow from there, and
keep walking outward until the time is spent, because a change that works can
break something three steps away. Along the way they measure each screen, press
everything twice, fail the requests, send a crowd of simulated people, and on
the local runtime stop the real database while pages are open. No model is used.

It also uses pages the way people do. It signs in with a code pasted from a
message, presses Enter, changes an answer and goes back, saves and opens the page
again, works from a phone and from another time zone, and holds the page to what
it says about itself: that a total adds up, that something was copied, that
signing out signed out. What happens only once is tried again before it is
reported.

A defect the change can reach fails the check, and one it cannot reach is a
warning. Set `policy.ui: warn` to report without failing, or `ui.enabled: false`
to turn it off.

`af explore` no longer loses everything it found when one control is covered,
no longer reports its own three second wait as a slow application, and no
longer calls a link to the current page broken. A workflow that lands on a page
answering 500 by pressing something is now told so.
