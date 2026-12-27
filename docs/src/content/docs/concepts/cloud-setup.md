---
title: Cloud setup changes
description: When a change touches Terraform or Kubernetes files, the run says what it would do to the real database, storage and app.
sidebar:
  order: 25
---

A small change in a setup file can delete a database. When your change touches
Terraform, Kubernetes YAML or kustomize files, the run reads them as they were
and as they are now, and says what the difference would do. There is nothing to
set up.

It only reads the files. It never runs Terraform, never asks your cloud and
needs no login, so it knows what the files say and not what is deployed.

## What stops the merge

- A database, bucket or disk is deleted, or replaced by an empty one. That
  includes one of several, when a `count` goes down or a `for_each` loses a key.
- Protection against deletion, or backups, are switched off.
- A database, its port or a bucket is opened to everybody on the internet. A new
  bucket that starts out open is a warning.
- A secret is written into a file in plain text.
- The app would stop: a port or health path it does not have, a variable it
  still reads is gone, or no copy of it is left.

Less memory, a smaller database machine and fewer copies of the app are
warnings. So is everything in a place whose name says that it is not production,
such as a `staging` folder or `dev.tfvars`.

Moving things around is fine: new files, new modules, and new names with a
`moved` block. Without that block, Terraform deletes the old resource and
creates an empty one, and the run says so.

## When it is meant to happen

Each finding that stops the merge shows a line to add in the same change, such as:

```hcl
# antifailure: intended data_loss aws_dynamodb_table.sessions
```

Put it in a file of the folder the finding names. The finding becomes a warning,
for that kind of finding, that resource, that folder and that change only.

## What it cannot read

A module from a registry, a value that only a plan knows, Terraform written as
JSON, and a file with a mistake in it are listed as not checked when your change
touches them. Helm charts, Bicep, CloudFormation, Pulumi and compose files are
named in the report, and nobody looked at what they would do. Patches in a
kustomize overlay are compared by themselves, and not merged into the base.

## Choosing what each finding does

```yaml
policy:
  security:
    security.cloud_setup.data_loss: fail
    security.cloud_setup.protection_off: fail
    security.cloud_setup.open_to_everybody: fail
    security.cloud_setup.plain_secret: fail
    security.cloud_setup.stops_app: fail
    security.cloud_setup.smaller: warn
    security.cloud_setup.intended: warn
    security.cloud_setup.not_checked: warn
```

These are the defaults.
