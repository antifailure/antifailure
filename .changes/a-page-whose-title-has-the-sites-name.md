# fixed

A page was reported as "shows something else when opened again" when only its
title differed.

"Environments" after a step inside the application and "Environments · Antifailure"
after a reload are the same page. The inspection of the interface compared the two
titles letter by letter. It now looks at what the step did to the page, and
whether opening the address again takes that back.

An opened record that is gone after a reload is found now even when the title stays
the same. That was missed before.
