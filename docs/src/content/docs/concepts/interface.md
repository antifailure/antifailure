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

**It maps every flow.** A state is a place somebody can stand: a page, an open
dialog, a chosen tab, the third step of a form. Every control in every state is
used once, and forms are really submitted, both filled in and empty. Orders 17
and 18 count as one place, and a menu that is on every page is followed once. It
maps up to 60 states, eight steps deep.

**The same work decides every time.** What decides whether the check passes is
always done to the end, on a fast machine and on a slow one. The 20 places nearest
your change get every check. Every other place your change touches gets the core
ones: it opens, nothing behind it fails, it holds still, it fits a phone and a
laptop, and it says so when its data does not arrive. The report names the places
that had the core checks only. Time left over goes to the rest of the application.

A change to an API or a migration names no page and can break any of them, so then
every place it mapped gets the core checks. Only a change to documents or tests
keeps to the start page.

**No page is left out without a word.** The report says how many places are
linked, how many were opened and how many were not, with the reason. A link that
nobody can see is counted and not followed. A page whose link could not be followed
counts as not looked at, and then the check is not a pass.

**It blames your application only for what your application did.** Another job on
the same machine can start a container and make the browser drop a request. The
request is then made again if it only asked to read, and otherwise the whole check
is made again. A press that failed is tried once more by itself with much more
time. A server error that was met once and not again is shown as a warning, and one
that several checks met decides.

**It holds the answers back.** To see whether a page jumps, what it asked for is
kept until the page is still, and then let in one answer at a time, in one order
and then in the other. How quick the server was that day makes no difference.

**Then it keeps going.** Something can work where you changed it and break
something else, so it walks on from the change in every order: invite somebody,
go back, open orders. The first 24 of these walks are always taken. There is no
last flow, and it does not pretend there is.
Every flow somebody could name has its turn, the ones that reach a page reading
what your change writes come sooner, and the run stops when its time is spent.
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

## What fails the check

A defect the change can reach fails it. A defect on a page the change does not
reach was there before, so it is a warning, and so is anything smaller than a
defect.

A defect that only the time left over found is a warning too, and says so. It is
real, and another machine might not have had the time to find it, so your check
does not turn on it.

An inspection that could not run, or that was stopped before the work that
decides was done, is reported as one and never as a clean pass. It names what it
did not reach and what was in the way, which can be the application, its rate limit
or the network of the machine. `af test` and `af ci` then exit `9`.

## What it did not look at

Every report says. It names the routes in your code that no flow reached, the
controls it would not press because they delete something or sign out, the text
whose contrast could not be measured over a picture, and in one sentence how
much the time left over did not reach.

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

`duration` is three minutes unless you say otherwise, and it is when the time
left over ends. The work that decides may go past it. At three times as long it
is stopped, so an application that hangs cannot hold a pull request up. An ignored finding still appears in the count. `enabled: false` turns the
inspection off, and `policy.ui: warn` reports without failing. Naming workflows
with the `--only` flag runs just those and skips it.

## See also

- [Agents](/docs/concepts/agents), for workflows you write yourself
- [Fault injection](/docs/guides/chaos), for proving the database recovers
