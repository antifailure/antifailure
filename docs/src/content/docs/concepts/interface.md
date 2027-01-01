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

**It says which looks it could not read.** A page is measured with longer text, with larger
text and in its dark colours when it has what it shows. One that still says it is loading
after 30 seconds is named in the report, and that alone does not change the answer.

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
is a page there. If you set `ui.duration`, each service gets that much time.
Otherwise, when the run has a deadline, the services share up to half the time left.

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

A button that is disabled until its form is filled in is pressed when it can be. A
"Save" that waits for something to be different gets one change: a name, a number, a
box or a choice, and never a web address, a user name or the language. A form that has
you type a name before it ends something is left alone. A button that nothing wakes up
is named in the report.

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
| Wrong answers | A wrong answer that the server refused before your change and takes now |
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
reach is a warning, and so is anything smaller than a
defect. When files changed and none can be tied to a page, or the change could not
be read, every page counts as reached.

Before a defect fails the check, it is looked for once more on the target branch. That
is a second app copy, built from the commit your change began at, with the same
`antifailure.yaml`, settings and masked data. It is started only when something would fail the
check, or when your change [takes a wrong answer](#a-wrong-answer-that-is-no-longer-refused).
It is removed afterwards.

| The target branch | The check |
| --- | --- |
| Shows the same defect, on the same page and screen, in the same situation | Listed under [Older problems](/docs/concepts/verdicts#a-warning-does-not-stop-the-merge) |
| Has no such page or control | Fails, and says that it is new |
| Does not show it in two looks, and your change shows it in two more | Fails, and says that it is new |
| Does not show it, and your change shows it in one of two more looks | Two more looks at the target branch decide. If it is not there either, something that does not work fails the check. Something that only looks wrong is a warning that says how often it showed on each side |
| Does not show it, and your change does not show it again either | Something that does not work is listed under "Could not be checked". Something that only looks wrong is a warning that says how often it showed on each side |
| Shows the same defect, and your change makes it a good deal worse | Counts as new |
| Shows some of the things a finding names | Only the others count, and the report names them |
| Could not be asked, or not within two minutes | Something that does not work is listed under "Could not be checked", so the check does not pass. Something that only looks wrong is a warning. Both say why |

An error that nothing caught can show on many pages. It is one problem in the report when it has
the same words and comes from the same place in the script, and the report names every page.
Numbers and ids in the words do not count, so "Order 12 is not there" and "Order 7 is not there"
are one error. Each page is still compared with the target branch by itself: an error that is new
on one page fails the check, also when other pages had it before.

A check on the target branch can leave something out, such as a button whose two quick
presses could not be compared, or a menu on a phone that could not be opened. Then nobody
knows whether the defect is old, and it counts as one that could not be asked about. It is
called neither old nor new.

The first defect that is certain to be new ends the questions, because it fails the check
by itself. Whatever was not compared by then is listed under "Could not be checked" with
that reason. It is compared in the next run, once the new one is gone or ignored.

A host that no egress rule names still gives a warning if the target branch asked for it
too. When nothing differs from the target branch, every such host gives a warning.

Nothing is let off when both sides would run what the change did, because then the target
branch cannot say what it was like before. That is so when the change touches
`antifailure.yaml` or a file it names, a settings file such as `.env` or a pipeline, or
the masking rules, and when a service runs a published image. Well known images that run
beside an application, such as `postgres`, `redis` or `axllent/mailpit`, do not count. For
any other image that this project does not make, set `external: true` under its build.

Such defects are listed under "Could not be checked", because nobody knows whether your
change made them. The report gives the reason once. When nothing else is wrong, its first line
is "Could not tell if this is ready to merge", and the check does not pass. Look at each one
and decide. The next run compares again if the reason is gone.

A seed can use any file of your change, so what it does is tried. The seed as it was
before the change fills two databases of its own, and the seed as it is now fills a third.
They are compared with each other. This happens only when something would fail the check,
and all three are removed afterwards. A seed that is one `pg_restore` of a file the change leaves alone
needs no trial.

- **The data is the same:** old defects are let off as described above.
- **The data is not the same:** nothing is let off. The report says so and names the
  tables.
- **Nobody can tell:** nothing is let off, and the report says why. For example, the old
  seed does not run, it starts a container, or the change touches a package file. A package
  that comes from a folder of your project, with `file:`, `injected` or a path in the lock file of Yarn 1, counts too.

The tables, their rules and every row have to be the same. What is new in every run of the
old seed, such as a random ID or the time, is compared by its kind: how long it is, whether
it is empty, which rows share it, and how far a time is from the moment the seed ran. The
words beside it, in a text or in JSON, have to be the same. When the seed picks words or
short codes at random, nobody can tell, so give its random generator a fixed start value.
No value of your data is written to a log or a report.

Each of them may run for five minutes at most, and for less when the seed of your change was
quick. An old script that has a fixed address in its text goes to that address again.

A command that makes the personas, `auth.seed`, is tried in the same way. On three copies of
the data of this run, the command runs twice as it was before the change and once as it is
now. When the accounts are the same, the target branch signs in with the old command, and
its old defects are let off. When they are not, or nobody can tell, nothing is let off. That
is so when the command fails there, for example because only your app makes the tables, when
it writes nothing to the database, or when it takes longer than two minutes. An account in
another service is not seen when the command writes to the database as well.

Both commands must be able to run as they were. A Go program that was built from a module of
this project and is installed elsewhere is the same for both versions, so nothing is let off.
This is seen only when the command in `antifailure.yaml` names the program. One that a script
starts, or one written in another language, is not noticed. Run it from its source, as in
`go run ./cmd/seed`.

Migrations that your app runs by itself do not count as a change of the data. When the
seed runs a new migration, they do.

The report says which of them it was.

When no file that git tracks differs from the base, and there is no new one, no
page is reached. In a pipeline this needs the name of the branch the change goes
to. It is known for a pull request on GitHub Actions, GitLab CI, Bitbucket
Pipelines, Azure Pipelines and Jenkins. On another system, set `AF_BASE_BRANCH` to
the target branch in the pipeline of the pull request, and only there.
`GITHUB_BASE_REF` still works for that too. The branch has to be fetched. Without
the name the base would be a guess, and defects count as they do for any other
change.

An inspection that could not run is reported as one, and never as a clean pass.

### A wrong answer that is no longer refused

When your change touches code that runs on the server, one wrong answer at a time is typed into
up to four fields of a form and sent. It is `!` in a field for an email address or for text, `-1`
in a field for a number, and nothing in a field that has to be filled in. It is sent even when the
browser itself would refuse it, because the check on the server is the one that counts.

Many forms rightly take anything. So up to six answers that were taken in each app are typed into
the target branch too. The check fails only when the target branch refuses the same answer in the
same field twice, and takes the right answer in between.

In every other case the report says nothing about it. That is so when the target branch takes the
answer too, when it has no such form or field, when it answers with an error, and when it could
not be asked. The report also says nothing when it is not clear that a changed file runs on the
server.

When the target branch cannot say what it was like before, for example because your change touches
`antifailure.yaml` or the test data is not the same, it is not asked about wrong answers either, and
the report says nothing about them.

Fields for passwords, codes and payments are left out, and so is a form that deletes something. If
your change means to take such an answer, add `no_longer_refused` under `ui.ignore`.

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

The inspection aims to finish in three minutes and can take up to twelve minutes
in all if page checks are still open. If you set `ui.duration`, that is the limit.
Wrong answers add up to 45 seconds to it when your change touches code that runs on the server.

An ignored finding still appears in the count. `enabled: false` turns the
inspection off, and `policy.ui: warn` reports without failing. Naming workflows
with the `--only` flag runs just those and skips it.

## See also

- [Agents](/docs/concepts/agents), for workflows you write yourself
- [Fault injection](/docs/guides/chaos), for proving the database recovers
