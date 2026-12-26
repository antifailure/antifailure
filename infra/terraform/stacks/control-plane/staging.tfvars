# Staging: app.dev.antifailure.dev
#
# Everything here is a decision, not a secret. The three values that are secret
# (subscription id, GitHub client id, GitHub client secret) are passed as
# TF_VAR_ environment variables by the deploy workflow and never written here.
#
# The region is centralus rather than the eastus in the variable defaults. The
# subscription's bonfire-allowed-locations policy permits eastus, centralus and
# global; the existing group was created in centralus and moving a Postgres
# flexible server between regions means recreating it.

resource_group_name = "af-cp-centralus"
location            = "centralus"
name                = "afcp"

# The public origin. Both of these must agree with the OAuth App's registered
# callback exactly, or sign-in fails with a redirect_uri mismatch that GitHub
# reports and this application never sees.
app_base_url        = "https://app.dev.antifailure.dev"
github_redirect_uri = "https://app.dev.antifailure.dev/auth/github/callback"

# One replica that stays up. Scaling to zero would save a few dollars and make
# the post-deploy health gate meaningless: the first probe would be measuring a
# cold start rather than the revision.
min_replicas = 1
max_replicas = 3

# FIVE, NOT THE TEN THIS STACK USED TO INHERIT, AND THE ARITHMETIC IS THE
# REASON RATHER THAN THRIFT.
#
# B1ms answers max_connections = 50, and Postgres holds back
# reserved_connections (5) and superuser_reserved_connections (10) for roles
# this application is deliberately not a member of. So it gets 35, not 50.
#
#   (max_replicas 3 + one rollback revision at min_replicas 1) x 10 = 40
#   plus 4 for the bootstrap job, the maintenance job, break-glass and backup
#   = 44 against 35. It did not fit and nothing computed it.
#
# At 5 the same sum is 24, which fits with room. Five connections per replica
# is ample for a control plane whose sign-in allowlist has two people on it;
# production keeps 10 because its server hands out 844.
#
# What this number cost when nobody owned it: deploy/cd/deploy.sh left every
# superseded revision active on the theory that a revision at zero traffic is
# free. It is not, it keeps min_replicas running, and forty six deploys meant
# forty six control plane processes holding forty six pools against those
# thirty five slots. /readyz answered "remaining connection slots are reserved
# for roles with privileges of the pg_use_reserved_connections role".
pool_max = 5

# Events are kept for a year on staging. Null would keep them forever, which on
# a partitioned table means a partition per month and no reason to ever drop
# one.
event_retention_months = 12

# The vault that already exists. Without this the module computes "afcp-kv",
# which is a different vault, and a plan that renames a Key Vault destroys it.
key_vault_name = "afcp-kv-centralus"

# Who may sign in.
#
# This deployment ran for its first days with no allowlist at all, which the
# application announced in its own start-up log --
#
#   sign-in is OPEN: any GitHub account may sign in (AF_SIGNIN_ALLOWLIST is not set)
#
# -- and nobody read. The brief said "keep signups closed behind an allowlist";
# the code for it was written, tested, and given no value.
#
# GitHub logins, lower-cased on read. Adding somebody is a change here and an
# apply, which is deliberate: an allowlist that can be edited in a portal is one
# nobody can review.
# Deliberately still a list, while production is null and open.
#
# Staging is where main lands before production and is not a customer surface,
# so there is no reason for it to admit anybody. It also keeps the closed mode
# exercised on a real deployment: a mode nothing runs is a mode nobody notices
# breaking, and this is the one that has to keep working for every self-hosted
# installation.
signin_allowlist = ["virsanghavi", "maksymrajszewski"]

# On for the two accounts above, which is what makes this a rehearsal of
# production rather than a different product. Both settings apply to the same
# sign-in: the list decides who reaches the door, this decides what is behind it.
self_serve_signup = true

# Where the accounts that list does not name are sent. Without it a refused
# visitor reads "ask an owner of this installation", which is the right answer
# for somebody self-hosting and the wrong one for a person who arrived from the
# marketing site. The contact page reaches a person.
signup_url = "https://antifailure.dev/contact"

# The GitHub App.
#
# Not a secret: an App ID is public, it appears in every JWT this control plane
# mints. The two values that are secret -- the PEM private key and the webhook
# secret -- are NOT here and are not managed by Terraform at all. GitHub mints
# the key once and shows it once, so Terraform cannot create it and must not own
# it; keyvault.tf reads both with a data source instead, which is also why
# setting this variable on a stack whose vault is missing them fails at plan
# rather than at the first delivery.
#
# Empty means no App, which is a supported way to run this: sign-in still works
# and /webhooks/github refuses every delivery rather than accepting unsigned
# ones. It was empty for the whole first week, which is why github_installations
# was empty, which is why everybody who signed in landed with no tenant.
github_app_id = "4756201"

# The Key Vault Secrets Officer grant on the human who runs Terraform here.
#
# True because it is true: the assignment exists on afcp-kv-centralus, it is
# what makes `az keyvault secret set` work for the two secrets Terraform
# deliberately does not own, and leaving this at its default of false makes
# every plan propose to destroy it. Removing a grant as a side effect of an
# unrelated apply is how somebody loses access to a vault at the worst moment.
#
# The default stays false in the module and that is right: the principal is
# whoever is calling, so on a stack that more than one identity plans, each of
# them would propose to replace the other's. Here exactly one person does.
assign_deployer_secret_officer = true

# And pinned, rather than "whoever is calling". That is the whole reason the
# module defaults the flag off: with this null the grant follows the caller, so
# the next identity to plan this stack proposes to replace it. This is the
# object id the grant already names.
deployer_principal_id = "3537595b-8059-4839-9cd8-04325c824291"

# The operator portal, on, so the surface is exercised somewhere before a
# person meets it in production.
#
# admin_pool_max is TWO here rather than the default four, and that number is
# not a preference. This database is B1ms with 35 usable connections. Staging
# needs 24 today; the portal at the default takes it to 40 and the module's own
# precondition refuses the plan; at two it needs 32 and fits. The precondition
# is the reason that arithmetic is visible at plan time rather than discovered
# as a 503.
operator_portal_enabled = true
admin_pool_max          = 2

# The same origins as production. Staging is not what antifailure.dev posts to,
# so nothing depends on this here; it is set so the cross origin path is one
# that has been exercised rather than one first tried in production. Both
# hostnames, for the same reason: a list of one here would mean the two origin
# path is first exercised on the plane a visitor is standing on.
site_origin = "https://antifailure.dev,https://www.antifailure.dev"

# The PostHog proxy, so the /ph route exists on staging before it is relied on
# in production. No project key here: staging's own hosted usage would land in
# the same PostHog project as production's and read as customers.
posthog_region = "us"

# ---------------------------------------------------------------------------
# Alerting.
# ---------------------------------------------------------------------------

# OFF, which is the stack's default, restated so the decision is visible in the
# file that is the whole configuration of this environment. Staging is where a
# bad deploy is supposed to be caught, so it breaks on purpose several times a
# week, and a page for that is a page somebody learns to ignore.
alerting_enabled = false

# Stated even though nothing reads it while alerting is off, so that turning
# alerting on here is a one line change with a threshold somebody chose rather
# than one inherited from a default. Staging runs on a B1ms database and a
# single replica, and its ordinary response time is not production's, so this
# is production's number with headroom rather than a measurement: 4000, twice
# production's 2000, because staging is allowed to be slow and is not allowed
# to page anybody for it.
response_time_threshold_ms = 4000

# ---------------------------------------------------------------------------
# The enterprise edition.
# ---------------------------------------------------------------------------

# ON, because cd.yml deploys ghcr.io/antifailure/control-plane-enterprise and
# its entry point exits before it listens without the sealing key this switch
# generates. Staging is the rehearsal of production, so it runs the edition
# production sells rather than the one self-hosters download.
#
# The organization the hosted licence is issued to. It is compared against the
# licence and against nothing else: every customer organization on this plane
# is gated by its own plan, and this names the installation.
enterprise_edition        = true
license_org               = "antifailure"
cms_anthropic_secret_name = "cms-anthropic-api-key"

# The public half of license-signing-key-hosted-2026-09, which sits in
# afcp-kv-centralus. Derived from the vault's copy by re-deriving the key from
# its seed and checking it equals the stored public half, rather than copied
# from a keygen printout nobody kept. A public key, not a secret.
license_public_keys = "hosted-2026-09=FoNrZRWV4hQhMKtPYwCHHvvtpjmOyYb5MEg6C4LBkoA"

# FOR ONE RELEASE, 0 ONLY COUNTS. The release before this one believes an event
# that comes late as if it had just happened: an approval of a fork whose label is
# off again, or a suspension lifted that is back. A rollback leaves the newer
# revision running, and what that one asks for GitHub delivers to the older. Take
# this out once the release a rollback would go to is one that has this setting.
# What failed since this was deployed is asked for then, up to three days back.
github_redeliver = "0"
