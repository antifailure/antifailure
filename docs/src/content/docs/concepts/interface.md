---
title: Interface
description: Every flow from what your change touches, on real screens, with the backend failing, and nothing to write or turn on.
sidebar:
  order: 21
---

Run `af test`. That is all there is to do.

Along with your workflows it maps the application, and inspects the interface as people meet it. A page passes
because it was measured, and never because the right words were on it. No model
is asked anything, so there is no key to set and no cost beyond a browser's
time.

`af ci` does the same on every pull request, and the findings are in the
comment.

## What it does

**It puts your change first.** It maps the application from the start page, and then
inspects the pages your change reaches before the others. In a Next.js project the
source files in the diff are followed through their imports to the pages that use
them, so a change to a button reaches every page that shows it. A changed page that
no link leads to is listed as not reached. In another framework, or when only a
stylesheet changed, it has no changed pages to put first.

**It opens the application you changed.** With more than one web service in
`antifailure.yaml`, each one the change can reach is opened. One is left out only when
every changed file belongs elsewhere and nothing in it uses one of them, and the report
names it with the reason. These open them all:

- a file that nothing assigns to a service, such as a shared package,
- a migration, `antifailure.yaml` and any file it names, also through a symbolic link, the
  `.env` beside it, `.dockerignore`, a Dockerfile,
- a source file outside every service that is too large to read, cannot be read or is a
  link. Inside a service it opens that one.

When every service has a Dockerfile that can be read in full and none of them copies the
changed file, only the first web service is opened. A submodule counts as copied when
anything in it is. Every build goes by the `.dockerignore` at the top of the project, so one
in another folder leaves nothing out.

A web service is taken to be an API, and not opened, when no page of it is found and its
folder has no template or component either. When it has one, the service is opened, and an
answer that is data says that it has no pages. The first web service is never left out for
this. A persona signs in to another service than the first only when its `sign_in_path`
is a page there. Each service opened has the full `ui.duration`.

**It leaves an application without pages alone.** When the start page is missing, it
goes to the addresses your workflows start from, and then to a page found in your code.
If none of them is a page and the addresses answer with data, there is no interface to
inspect. A missing start page is a defect when a workflow starts there,
or when your Next.js code has a page there or had one before the change. In another
framework the report warns when the change takes away a route for `/`, or deletes, moves
or edits a template. A home page lost in another way, such as a setting, is not seen.

**It maps every flow.** A state is a place somebody can stand: a page, an open
dialog, a chosen tab, the third step of a form. Every control in every state is
used once, and forms are really submitted, both filled in and empty. Orders 17
and 18 count as one place. It maps up to 60 states, eight steps deep, and inspects the
20 nearest your change. The report says what was left out.

**Then it keeps going.** Something can work where you changed it and break
something else, so it walks on from the change in every order: invite somebody,
go back, open orders. There is no last flow, and it does not pretend there is.
Every flow somebody could name has its turn, the ones that reach a page reading
what your change writes come sooner. The walks end when the time is spent, or after
five minutes or a third of `ui.duration`, whichever of the two is longer.
The report says how likely the next flow was to show something new.

**It breaks what the page depends on.** Requests are answered with errors, left
hanging and cut off. On the local runtime the real database is stopped while
pages are open and forms are half filled, then started again.

**It sends a crowd.** Simulated people with different devices, networks and
patience use the pages. A finding they met carries how many met it and the 95
percent interval on that rate. They are drawn from a fixed table and are not a
claim about your own visitors.

## What it finds

| Where | Findings |
| --- | --- |
| On the screen | Text cut off, text printed over text, a page that scrolls sideways, a control something is covering, contrast too low to read, a broken image, `undefined` where a value goes, a layout that breaks with longer or larger text |
| In use | A control that does nothing, a link to a page that is not there, a form sent twice by a double press, a search showing the answer to an earlier question, keyboard focus that is trapped or cannot be seen |
| Signing in | A second factor that shows its own code or accepts any code, a password anybody behind you can read, a refused sign in that says nothing |
| On a phone | Something a laptop can reach and a phone cannot, a button that waits for a mouse to hover, a page never sized for phones, zooming turned off, a dialog taller than the screen with its buttons past the edge |
| For other people | A name with an apostrophe or an accent refused, an address with a plus sign refused, a day that moves by one in another time zone, dark mode that cannot be read, a label that leads to the wrong field, pasting blocked |
| Over time | A message gone before it can be read, an old error left beside a new success, fields emptied by one mistake, a button that never becomes available, a page that will not scroll after a dialog closes, an address that shows something else when it is opened again, a request asked over and over |
| Keeping its word | A total that is not the sum of its lines, a column sorted as words, "Copied" with the wrong thing on the clipboard, "Saved" for something that is back as before tomorrow, a count that stays after everything is read, signing out that leaves the account open |
| Choices | An answer that is changed and still shown as it was, a price that follows the choice on one part of the page and not another, a filter that looks past the last page, a list where Enter picks a different option |
| Other ways of working | Links that will not open in a new tab, a Back button that changes only the address, something only a mouse can press, single letter shortcuts that eat what is typed, Enter taken away from people who write in Japanese, a list that closes under a slow press, content that needs an animation to appear, a choice that disappears in a high contrast theme, a countdown that stops while the laptop sleeps |
| Underneath | An error nothing caught, a script that never arrived, a server page the browser rendered differently, a request that answered 500 |
| When things fail | "Saved" when it was not, loading forever, a failure shown as having no data, typed text that is lost, an internal error shown to a person, a page that does not come back |
| After something else | Any of these on a page that is fine by itself |

## The same page before and after your change

`af ci` runs the version before your change in a copy of its own, made from the same data.
It opens the same pages in both, as the same people, and reads what they say. Every
page is opened twice in each copy. What differs between two openings of one copy, such as
the time or a key made by chance, is left out, and the report says how many places
that were.

Before the report tells a difference, both copies are opened once more, at the same time and
after the workflows. It is told only when each copy still says what it said at first. A count of
unread entries, or of the last few minutes, moves without any change, so it is left out.

Your workflows run in both copies, and can change a number in both, such as a total after a
new order. It is told when it is still wrong by the same amount or by the same factor. Any other
number that moved is left out, and the report counts it.

These are problems and fail the check:

| Rule | What happened |
| --- | --- |
| `ui.page_lost` | A page that opened before answers with an error, closes the connection, or has almost no text and no new line. |
| `ui.list_emptied` | A list that showed rows shows none, the page says that it failed to load or shows an error, and no table in the database has fewer rows. |

A page with a problem is opened two more times, after the version before your change has
answered. If it is well both times, the report only names it: an app that has just started
can still be filling a cache or an index. If it is well one time of two, the report says
that it could not tell.

A page that was wrong in only one look of two is opened two more times as well. When it was
almost empty, it gets three times as long to appear as before your change, 15 seconds at most.
If it is well both times, the report names it as not compared.

A list can also be empty without a word about a failure. A new filter looks the same as a
list that broke. So the report names the page first and says that it could not tell if
the change is ready to merge. To accept it, add kind `list_emptied`, the page and a reason
under `ui.ignore`. A page with almost no text and a new line, such as "Please sign in", is
told in the same way, with kind `page_lost`.

The report also says that it could not tell when a page gives no answer in time only with
your change, when somebody can no longer sign in, or when the app asks for fewer requests
(429) before each kind of page was opened once. When only more pages of the same kind are
left, the report just says how many.
With `policy.ui` set to `warn` or `ignore`, none of this holds the merge.

A number that is different, or rows that are missing from a list, are a question and
never fail the check. They stand first in the report: "The pages say something else
than before this change. Did you mean to?", with the number before and now. A total you put right looks the same as
one you broke, so only you can say. In a pull request the report shows
numbers, counts and the names of columns that stand in your own files. Names and other text
of a page stay in the report on your computer, and so do dates and numbers of more than
seven digits, because they can be a birthday or a telephone.

If a problem is meant, add its kind without `ui.`, its page and a reason under `ui.ignore`.

The report says that the pages were not compared, and why, when your change alters the
settings the copies run with, when a service runs an image that is not built here, or when
the version before did not start. It also names pages and people it left out, because it opens
pages for 90 seconds, one of each kind first, and signs in up to four people.

It cannot find a number that was wrong before as well, a page that only a form leads
to, a form that keeps a wrong value, a menu link that is gone, a list that now has more rows
than before, or a mistake in how something looks.

## What fails the check

A defect the change can reach fails it. A defect on a page the change does not
reach was there before, so it is a warning, and so is anything smaller than a
defect. When files changed and none can be tied to a page, or the change could not
be read, a defect still fails the check, and the report says that it may be older
than the change.

When no file that git tracks differs from the base, and there is no new one, no
page is reached. In a pipeline this needs the name of the branch the change goes
to. GitHub gives it for a pull request, in `GITHUB_BASE_REF`. Elsewhere, set that
variable to the target branch in the pipeline of the merge request, and only
there, and fetch the branch. Without it the base would be a guess, and defects
count as they do for any other change.

An inspection that could not run is reported as one, and never as a clean pass.

## What it did not look at

Every report says. It names the routes in your code that no flow reached, the
controls it would not press because they delete something or sign out, the text
whose contrast could not be measured over a picture, and what the time did not
allow.

It finds kinds of mistakes, and it can only find a kind it knows. Something that
is wrong in a way nobody has described to it, or wrong only to somebody who
knows your business, goes past. Write a workflow for what matters most to you,
and it runs beside this.

It also says small things a careful designer would send back: a short button
label on two lines, thin small text, a row a few pixels out of line, a colour a
hair away from one of your own, a full height screen that opens under a phone
browser's bar, an animation that lays the page out on every frame, a shared link
with no picture. Those are advice and never fail anything.

Many simulated people arrive from one address, so an application with a rate
limit may answer 429. Each refused `GET` is made again after the wait the application
asks for, and the report says how many there were. A refused form is not sent again.

An application that answers 502, 503 or 504 just after its environment kept it
from reaching a blocked host is a warning that names the host. A 500 at that
moment still fails, because the same will happen on the day that host is down.

## If you want to change something

Most projects never write this block.

```yaml
ui:
  duration: 10m
  ignore:
    - kind: text_clipped
      path: /
      reason: The ticker is meant to run off the edge.
```

`duration` is three minutes unless you say otherwise, and it goes on the change
first. An ignored finding still appears in the count. `enabled: false` turns the
inspection off, and `policy.ui: warn` reports without failing. Naming workflows
with the `--only` flag runs just those and skips it.

## See also

- [Agents](/docs/concepts/agents), for workflows you write yourself
- [Fault injection](/docs/guides/chaos), for proving the database recovers
