---
title: The database is not answering
description: Azure reports the flexible server as not alive. This is the one unambiguous database signal.
sidebar:
  order: 14
---

**Alert:** `database-unreachable`. **Severity 0.**

Azure's own `is_db_alive` metric went to zero. Every other database alert on
this stack is a number crossing a line somebody chose. This one is the platform
saying the server did not answer.

It is here even though the production assessment did not ask for it, because
without it the first news of a dead database arrives as a wave of 5xx, and
whoever reads that page starts by looking at the application.

## What it means in production, which has no standby

Production runs one server, a `B_Standard_B2s`, with `high_availability = false`
in `production.tfvars`, which says why and what turning it on costs. There is
no second server to fail over to. When this alert fires, the control plane is
down until the server answers again, whatever the application's own health
says, and no failover is coming.

If it clears on its own within a few minutes, Azure restarted the server, which
it does after a host failure or a maintenance event; read the server's activity
log in the portal afterwards to see which. If it **stays** on, check the server
before the application:

```sh
az postgres flexible-server show -g af-cp-prod-centralus -n afcpprod-pg \
  --query "{state:state,ha:highAvailability,zone:availabilityZone}" -o json
```

## What protects the data

Point in time recovery, which production holds for 35 days at a five minute
recovery point objective, with backups that leave the region. It is also what
protects against a bad migration, a `DROP TABLE` or a corrupting defect, which a
standby would not: a standby has the same rows. The restore procedure is on the
[operations page](/docs/self-hosting/operations).

**Read that page before restoring anything.** A restore that appears to succeed
can leave a control plane that answers every query and isolates nothing,
because roles live in the cluster rather than in the dump and row level security
can survive as text without surviving as behaviour. `af-control-plane-backup
restore` exits 3 when the restored database does not match its manifest, and a
database that exited 3 must not be served from.

## What not to do

**Do not restart the server by hand while Azure reports it restarting.** A
restart on top of one in progress is two, and the second waits for the first.
With high availability turned on, the same goes for a manual failover: Azure is
already doing it.

**Do not restore over the live database.** The tool refuses; do not work around
the refusal. Restore beside it and switch.
