---
title: Approval before merge
description: Require a second person to approve a commit before the Antifailure check passes on GitHub.
sidebar:
  order: 13
---

On Team and Enterprise, open **Settings** and find **Approval before merge**.
Choose the lowest role that can approve and save the rule. It starts off.
An owner can approve for an admin, and either can approve for a member.
Viewers cannot approve. Only an owner can lower a rule that asks for an owner,
or turn it off. The audit log keeps every change of the rule.

Whoever opened the pull request cannot approve it. Neither can anybody who
pushed to it after it was opened, or who pushed its newest commit. A later push
by someone else, or by a bot, changes nothing about that. GitHub account IDs
identify people, so a changed username makes no difference. Antifailure sees who
pushed, and cannot see who wrote. If a colleague pushes your commits for you,
they count as the author and you do not. The same goes for a bot that commits
what you asked it to.

In GitHub, open the repository's **Settings**, then **Rules** and **Rulesets**.
Edit an active ruleset for the target branch. Under **Require status checks
to pass**, add **Antifailure** from the GitHub App and save. The installation
needs [permission to write checks](/docs/self-hosting/production/). Without a
required check, GitHub can still allow a merge.

The rule applies the next time Antifailure publishes a check. Once the checks
pass, follow **Waiting for approval** to the [change record](/docs/enterprise/change-record/).
Choose **Approve** and confirm the commit, run and target branch. Approval
covers just that combination. A new commit, another run or a different target
needs its own approval. Antifailure notices a change of target when GitHub
reports it, usually moments later. Switching back to an approved target restores
approval for the same commit and run.

An approval counts while the person who gave it still has the role the rule asks
for. When you raise the rule, Antifailure checks open pull requests again right
away. When somebody leaves or gets a lower role, their approvals stop counting
and the check waits again within about five minutes.

GitHub checks belong to commits. If two open pull requests in the same
repository share a commit, both need approval. Closing one leaves only the
other to approve. A draft counts too. If it has no passing run yet, mark it
ready for review and get approval, close it, or move it to another commit.

If GitHub cannot identify both authors, approval waits. If GitHub has no
record of who pushed the commit, push again before asking for approval.
Permission to run a fork is separate.

Turning the rule off releases held checks on open pull requests. If the plan
or license stops covering the rule, the next update releases them. The control
plane also revisits held checks in the background.
