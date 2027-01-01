---
title: Change records
description: Find what ran on a pull request, which data it used, what broke and which checks had no answer.
sidebar:
  order: 12
---

Open **Changes** to see the latest pull request on Free. Team and Enterprise
keep the full history with search and export. Every enterprise license includes
this capability. The organization still needs a plan that includes history.

Search by title, branch, author, commit prefix or pull request number such as
`#12`. Open a change to see what broke, what went unchecked, which tasks ran
and how the database copy was checked for personal data. A check that could
not finish has no answer.

**Older problems** lists what the target branch showed in the same run. This
change did not cause those problems, so they stay out of what broke and out of
the number of issues in the list.

**What was not checked** includes missed migration files, routes the load
test left out and gaps in access checks. For masking, the record gives counts
of columns still open or unread. It omits their names.

A failure test shows whether recovery held, broke or could not be verified.
A data rule that already failed before the test cannot show that the test
broke it.

Each commit shows its latest attempt. A fork approval names the person who
allowed that exact commit to run. A new commit clears the approval. The record
lists who merged the change separately.

The summary never stores rows or column names from data rules, quoted evidence
or detail fields from the report. It leaves out SQL and error fields. It keeps up to 200 entries per list and 300
characters per text field. The file marks a shortened summary with `cut`.
Older runs show their saved report.

With the `data.export` permission, **Export JSON** downloads one record with
its commits and approval. Version 1 includes `version`, `exportedAt` and
`exportedBy`. **Export CSV** downloads one row per matching pull request,
newest first. If more than 10,000 match, the file stops there and the
`X-Antifailure-Truncated` header is `true`. Both downloads enter the audit log.
