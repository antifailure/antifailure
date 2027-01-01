# The control plane itself, and the job that makes its database usable.
#
# Container Apps rather than AKS, deliberately. The control plane is one web
# process and a Postgres. The cheapest always-on AKS control plane is about 75
# USD a month before a single node runs; this whole stack is roughly 30 to 45.
# A cluster buys nothing here. The Helm chart in deploy/helm covers anyone who
# wants it on Kubernetes anyway, and it installs on any conformant cluster.

resource "azurerm_container_app_environment" "this" {
  name                       = "${var.name}-env"
  location                   = var.location
  resource_group_name        = var.resource_group_name
  infrastructure_subnet_id   = azurerm_subnet.apps.id
  log_analytics_workspace_id = var.log_analytics_id

  # The environment keeps a public ingress for the app; the database stays
  # private because it is on its own delegated subnet with no public endpoint.
  internal_load_balancer_enabled = false

  # DECLARED BECAUSE AZURE CREATES IT, NOT BECAUSE THIS MODULE ASKED FOR IT.
  #
  # Azure attaches a default Consumption workload profile to every managed
  # environment. Terraform did not create it, so the next plan proposes to
  # REMOVE it, quietly, as a `- workload_profile` block inside an otherwise
  # uninteresting in-place update. Left undeclared, every apply forever tries to
  # delete a profile the platform immediately puts back, so the stack never
  # converges and every plan carries a change that is not a change. The same
  # thing happens on the database subnet's Microsoft.Storage service endpoint,
  # and it is declared there for the same reason.
  #
  # A plan that always shows a diff is a plan people stop reading, which is how
  # a real destroy goes past a reviewer.
  workload_profile {
    name                  = "Consumption"
    workload_profile_type = "Consumption"
    maximum_count         = 0
    minimum_count         = 0
  }

  tags = var.tags
}

locals {
  # Resolved once, because three resources pull it and three copies of this
  # expression is three chances for the bootstrap job to migrate a database for
  # a build the application is not running.
  image = var.image_digest != "" ? "${var.image_repository}@${var.image_digest}" : "${var.image_repository}:${var.image_tag}"
}

# ---------------------------------------------------------------------------
# The bootstrap job.
#
# Applies the schema and grants the application role its membership in
# antifailure_app. Nothing else does this: the migrations create that group role
# NOLOGIN and cannot know what the operator named their login role, and the
# application connects as the unprivileged role and could not grant itself
# anything.
#
# Without it a fresh install migrates cleanly, starts, answers /health with 200,
# and cannot read a single table, because a role with no USAGE on the schema is
# told the relation does not exist rather than that it lacks permission.
#
# It runs INSIDE the VNet, which is the other reason it is a job here rather
# than a postgresql provider block: the server has no public endpoint and
# Terraform, running on a laptop or in CI, cannot reach it.
# ---------------------------------------------------------------------------
resource "azurerm_container_app_job" "bootstrap" {
  name                         = "${var.name}-bootstrap"
  location                     = var.location
  resource_group_name          = var.resource_group_name
  container_app_environment_id = azurerm_container_app_environment.this.id

  # Named because Azure assigns it. Left unsaid, every apply plans to unset
  # the profile this is actually running on -- noise in a plan that has to be
  # read in full to be safe, which is how a real change gets skimmed past.
  workload_profile_name = "Consumption"

  replica_timeout_in_seconds = 600
  replica_retry_limit        = 2
  manual_trigger_config {
    parallelism              = 1
    replica_completion_count = 1
  }

  identity {
    type         = "UserAssigned"
    identity_ids = [azurerm_user_assigned_identity.app.id]
  }


  dynamic "secret" {
    for_each = toset(concat(
      ["database-url", "migration-database-url"],
      var.operator_portal_enabled ? ["admin-database-url"] : [],
    ))
    content {
      name                = secret.value
      identity            = azurerm_user_assigned_identity.app.id
      key_vault_secret_id = local.secret_by_name[secret.value].versionless_id
    }
  }

  template {
    container {
      name    = "bootstrap"
      image   = local.image
      cpu     = 0.5
      memory  = "1Gi"
      command = ["node", "bootstrap.mjs"]

      env {
        name        = "AF_DATABASE_URL"
        secret_name = "database-url"
      }
      env {
        name        = "AF_MIGRATION_DATABASE_URL"
        secret_name = "migration-database-url"
      }

      # The operator credential reaches this job so the job can CREATE it.
      #
      # A dynamic block rather than always set, and here the two readings are
      # not close: the bootstrap treats unset as "this installation has no
      # operator portal" and an empty string as a URL it cannot parse, which
      # stops the job and therefore the deploy. There is no intent an empty
      # value here would express.
      #
      # `antifailure_admin` is created NOLOGIN with no password by the
      # migrations, exactly as `antifailure_app` is, and nothing else in this
      # repository ever gives it one. Without this the application's
      # AF_ADMIN_DATABASE_URL would name a role no client can authenticate as,
      # and createAdminPool is awaited at start-up, so the whole control plane
      # would refuse to start rather than merely lose its portal.
      dynamic "env" {
        for_each = var.operator_portal_enabled ? [1] : []
        content {
          name        = "AF_ADMIN_DATABASE_URL"
          secret_name = "admin-database-url"
        }
      }
    }
  }

  tags = var.tags

  # The same split of ownership the app has, for the same reason, and it was
  # missing here.
  #
  # Continuous deployment points this job at the image it is about to deploy and
  # runs it, so the image on this job is the deploy pipeline's, not Terraform's.
  # Without this line every apply plans to put it back to var.image_tag: the
  # plan that added the sign-in allowlist also proposed reverting the migration
  # job to v0.1.1, which is a build from before /readyz existed.
  #
  # It would have healed itself on the next deploy, and that is not a defence.
  # An apply that silently rolls back the thing that migrates the database is
  # exactly the shape of the drift that has now bitten this stack three times.
  lifecycle {
    ignore_changes = [template[0].container[0].image]
  }

  # The extension allow-list too, and not only the database. Without it the
  # first migration is refused and this job fails, which is exactly what it did.
  depends_on = [
    azurerm_role_assignment.app_reads_secrets,
    azurerm_postgresql_flexible_server_database.this,
    azurerm_postgresql_flexible_server_configuration.extensions,
  ]
}

# ---------------------------------------------------------------------------
# Partition maintenance.
#
# The events table is partitioned by month and a range-partitioned table with no
# partition for an incoming row does not slow down, it fails. Creating them
# ahead is DDL, so it needs the privileged role, and that is exactly why it is
# here and not in the app: otherwise every replica serving public traffic would
# be holding a credential that can ALTER TABLE.
# ---------------------------------------------------------------------------
resource "azurerm_container_app_job" "maintenance" {
  name                         = "${var.name}-maintenance"
  location                     = var.location
  resource_group_name          = var.resource_group_name
  container_app_environment_id = azurerm_container_app_environment.this.id

  # Named because Azure assigns it. Left unsaid, every apply plans to unset
  # the profile this is actually running on -- noise in a plan that has to be
  # read in full to be safe, which is how a real change gets skimmed past.
  workload_profile_name = "Consumption"

  replica_timeout_in_seconds = 900
  replica_retry_limit        = 2
  schedule_trigger_config {
    cron_expression          = var.maintenance_cron
    parallelism              = 1
    replica_completion_count = 1
  }

  identity {
    type         = "UserAssigned"
    identity_ids = [azurerm_user_assigned_identity.app.id]
  }


  secret {
    name                = "migration-database-url"
    identity            = azurerm_user_assigned_identity.app.id
    key_vault_secret_id = local.secret_by_name["migration-database-url"].versionless_id
  }

  template {
    container {
      name    = "maintenance"
      image   = local.image
      cpu     = 0.5
      memory  = "1Gi"
      command = ["node", "maintenance.mjs"]

      env {
        name        = "AF_MAINTENANCE_DATABASE_URL"
        secret_name = "migration-database-url"
      }
      dynamic "env" {
        for_each = var.event_retention_months == null ? [] : [var.event_retention_months]
        content {
          name  = "AF_EVENT_RETENTION_MONTHS"
          value = tostring(env.value)
        }
      }
    }
  }

  tags = var.tags

  depends_on = [azurerm_role_assignment.app_reads_secrets]
}

# ---------------------------------------------------------------------------
# Re-sealing, on demand.
#
# WHY A JOB AND NOT A DOCUMENTED COMMAND. Postgres has no public endpoint, so a
# command an operator runs on a laptop cannot reach it. Re-sealing also needs a
# role row level security does not apply to, because it rewrites every tenant's
# rows and a tool that silently re-sealed one tenant's and reported success would
# be the worst outcome available here. Both of those are already true of the
# maintenance job, so this is the same shape with a different command.
#
# MANUAL, not scheduled. Re-sealing is a step in a rotation somebody is
# performing, and a cron that re-sealed on its own would move rows to whatever
# version the environment happened to hold, which is a decision rather than
# maintenance. Start it with:
#
#   az containerapp job start -n <name>-reseal -g <group>
#
# It is idempotent and resumable, so starting it twice is safe and starting it
# again after it was interrupted continues from where it stopped.
#
# It carries BOTH key variables and the version, because opening a row needs the
# key it was sealed under and the job is the thing that is holding two at once.
# ---------------------------------------------------------------------------
resource "azurerm_container_app_job" "reseal" {
  # While ANY sealing key is configured, not only the generated v1. The end of a
  # rotation sets provider_key_secret_enabled to false, and a job that followed
  # that flag alone was destroyed by the very step that finishes the first
  # rotation, leaving every later rotation with nothing to run.
  count                        = (var.provider_key_secret_enabled || var.provider_key_secrets_name != "") ? 1 : 0
  name                         = "${var.name}-reseal"
  location                     = var.location
  resource_group_name          = var.resource_group_name
  container_app_environment_id = azurerm_container_app_environment.this.id

  workload_profile_name = "Consumption"

  # Longer than the maintenance job's. Re-sealing opens and rewrites one row at a
  # time in its own transaction, and the number of rows is the number of stored
  # customer credentials rather than a constant.
  replica_timeout_in_seconds = 1800
  # Zero, on purpose. A retry would re-run a job that is already idempotent and
  # whose FAILURE is a thing to read rather than to repeat: a row that could not
  # be opened is reported per row and will not open on a second attempt either.
  replica_retry_limit = 0

  manual_trigger_config {
    parallelism              = 1
    replica_completion_count = 1
  }

  identity {
    type         = "UserAssigned"
    identity_ids = [azurerm_user_assigned_identity.app.id]
  }

  dynamic "secret" {
    # provider-key-secret only while it exists. Once a rotation has removed v1
    # there is no such secret in the vault and no key in local.secret_by_name, so
    # an unconditional reference would fail the plan that removes it.
    for_each = toset(concat(["migration-database-url"], var.provider_key_secret_enabled ? ["provider-key-secret"] : []))
    content {
      name                = secret.value
      identity            = azurerm_user_assigned_identity.app.id
      key_vault_secret_id = local.secret_by_name[secret.value].versionless_id
    }
  }

  dynamic "secret" {
    for_each = local.provider_key_secrets_id
    content {
      name                = secret.key
      identity            = azurerm_user_assigned_identity.app.id
      key_vault_secret_id = secret.value
    }
  }

  template {
    container {
      name   = "reseal"
      image  = local.image
      cpu    = 0.5
      memory = "1Gi"
      # No connection string in the argument list, and that is not tidiness. A
      # container app job's command is not run through a shell, so a value here
      # could not be an environment reference even if we wanted one, and a
      # connection string spelled out would be a database password visible in the
      # revision template and in every `az containerapp job show`. The command
      # reads AF_RESEAL_DATABASE_URL below instead.
      #
      # Starting it with no override applies, which is what somebody mid-rotation
      # means by starting it. A dry run or a check is the same job started with a
      # command override adding --dry-run or --check, so the two never drift
      # apart the way two jobs would.
      # The image's launcher rather than a source path, so the same command re-seals
      # every table the image's edition seals: the enterprise image registers the
      # audit stream's collector credentials before the tool runs.
      command = ["node", "backup-cli.mjs", "reseal"]

      env {
        name        = "AF_RESEAL_DATABASE_URL"
        secret_name = "migration-database-url"
      }
      dynamic "env" {
        for_each = var.provider_key_secret_enabled ? [1] : []
        content {
          name        = "AF_PROVIDER_KEY_SECRET"
          secret_name = "provider-key-secret"
        }
      }
      dynamic "env" {
        for_each = var.provider_key_secrets_name == "" ? [] : [1]
        content {
          name        = "AF_PROVIDER_KEY_SECRETS"
          secret_name = var.provider_key_secrets_name
        }
      }
      dynamic "env" {
        for_each = var.provider_key_version == "" ? [] : [var.provider_key_version]
        content {
          name  = "AF_PROVIDER_KEY_VERSION"
          value = env.value
        }
      }
    }
  }

  tags = var.tags

  # The image belongs to deploy/cd/deploy.sh, which moves this job to the tested
  # image after both health gates, as it does the bootstrap job above. Without
  # this, any apply that reaches the job would put image_tag's default back on
  # it, and that default can be a release with no backup-cli.mjs in it at all.
  # The command, secrets and variables stay Terraform's, which is why changing
  # them is a guarded hand apply: see docs/self-hosting/rotating-secrets.
  lifecycle {
    ignore_changes = [template[0].container[0].image]
  }

  depends_on = [azurerm_role_assignment.app_reads_secrets]
}

# ---------------------------------------------------------------------------
# The application.
#
# Note what is NOT in its environment: AF_MIGRATION_DATABASE_URL and
# AF_MAINTENANCE_DATABASE_URL. The serving process holds no credential that can
# run DDL. AF_MIGRATE is absent for the same reason, and because migrations
# racing across replicas at startup is a worse way to apply a schema than a job
# that runs once.
# ---------------------------------------------------------------------------
resource "azurerm_container_app" "this" {
  name                         = "${var.name}-app"
  resource_group_name          = var.resource_group_name
  container_app_environment_id = azurerm_container_app_environment.this.id

  # Named because Azure assigns it. Left unsaid, every apply plans to unset
  # the profile this is actually running on -- noise in a plan that has to be
  # read in full to be safe, which is how a real change gets skimmed past.
  workload_profile_name = "Consumption"

  # Multiple, so that a rollback is a traffic shift rather than a redeploy.
  #
  # In Single mode the previous revision is deactivated the moment the new one
  # is provisioned, so recovering from a bad deploy means building and starting
  # the old image again: minutes, during which the bad revision is serving. In
  # Multiple mode the old revision is still running with zero traffic, and
  # rolling back is one API call that takes effect in seconds.
  #
  # This is what makes the post-deploy health gate in .github/workflows/cd.yml
  # able to promise anything. A gate that detects a bad deploy and cannot undo
  # it quickly is a notification, not a gate.
  revision_mode = "Multiple"

  identity {
    type         = "UserAssigned"
    identity_ids = [azurerm_user_assigned_identity.app.id]
  }


  dynamic "secret" {
    for_each = toset(concat(
      ["database-url", "github-client-id", "github-client-secret", "github-redirect-uri"],
      var.provider_key_secret_enabled ? ["provider-key-secret"] : [],
      var.operator_portal_enabled ? ["admin-database-url"] : [],
      var.analytics_enabled ? ["analytics-surrogate-secret"] : [],
      var.enterprise_edition ? ["ee-sso-key"] : [],
    ))
    content {
      name                = secret.value
      identity            = azurerm_user_assigned_identity.app.id
      key_vault_secret_id = local.secret_by_name[secret.value].versionless_id
    }
  }

  # Reference externally minted credentials without managing their values.
  # GitHub and Stripe references do not require a vault read while planning.
  dynamic "secret" {
    for_each = merge(
      local.github_app_secret_ids,
      local.stripe_secret_ids,
      local.license_secret_ids,
      local.provider_key_secrets_id,
      local.workflow_model_secret_id,
      local.cms_anthropic_secret_id,
      local.agentrail_secret_ids,
      var.mail_from == "" ? {} : {
        "resend-api-key" = data.azurerm_key_vault_secret.resend_api_key[0].versionless_id
      },
    )
    content {
      name                = secret.key
      identity            = azurerm_user_assigned_identity.app.id
      key_vault_secret_id = secret.value
    }
  }

  ingress {
    external_enabled = true
    target_port      = 8080
    transport        = "auto"
    # TLS terminates at the ingress and Azure will not serve this without it.
    # An installation that set AF_INSECURE_COOKIES here would be sending session
    # cookies without the Secure attribute over a public route, so it is not
    # configurable from this module at all.
    allow_insecure_connections = false

    # The weights here are the INITIAL state only. Continuous deployment owns
    # them afterwards: it puts a new revision in at zero, checks it, and then
    # shifts. See the lifecycle block below.
    traffic_weight {
      latest_revision = true
      percentage      = 100
    }
  }

  template {
    min_replicas = var.min_replicas
    max_replicas = var.max_replicas

    # Stated rather than inherited. Without a rule the platform scales on ten
    # concurrent requests per replica, which is the number production ran on
    # for its first release without anybody having chosen it.
    http_scale_rule {
      name                = "http-concurrency"
      concurrent_requests = tostring(var.concurrent_requests)
    }

    dynamic "volume" {
      for_each = azurerm_container_app_environment_storage.recordings
      content {
        name         = "recordings"
        storage_name = volume.value.name
        storage_type = "AzureFile"
        # Both images run as node.
        mount_options = "uid=1000,gid=1000,dir_mode=0700,file_mode=0600"
      }
    }

    container {
      name   = "control-plane"
      image  = local.image
      cpu    = var.app_cpu
      memory = var.app_memory

      env {
        name        = "AF_DATABASE_URL"
        secret_name = "database-url"
      }
      env {
        name        = "AF_GITHUB_CLIENT_ID"
        secret_name = "github-client-id"
      }
      env {
        name        = "AF_GITHUB_CLIENT_SECRET"
        secret_name = "github-client-secret"
      }
      env {
        name        = "AF_GITHUB_REDIRECT_URI"
        secret_name = "github-redirect-uri"
      }
      env {
        name  = "AF_PORT"
        value = "8080"
      }
      env {
        name  = "AF_POOL_MAX"
        value = tostring(var.pool_max)
      }
      # Which X-Forwarded-For entry is the client. The ingress appends the peer
      # it saw as the LAST entry and leaves whatever the caller sent in front,
      # so the count is from the right. See web/apps/api/src/clientaddress.ts.
      env {
        name  = "AF_TRUSTED_PROXY_HOPS"
        value = tostring(var.trusted_proxy_hops)
      }
      dynamic "volume_mounts" {
        for_each = var.recordings_share_enabled ? [1] : []
        content {
          name = "recordings"
          path = "/recordings"
        }
      }
      # How much each organization may keep of the run recordings it uploads,
      # while they are in this stack's own database. On the share the plan of
      # each organization decides. See web/apps/api/src/artifacts/quota.ts.
      dynamic "env" {
        for_each = var.recordings_share_enabled ? [] : [var.artifact_org_quota_mib]
        content {
          name  = "AF_ARTIFACT_ORG_QUOTA_MIB"
          value = tostring(env.value)
        }
      }
      dynamic "env" {
        for_each = var.recordings_share_enabled ? ["/recordings"] : []
        content {
          name  = "AF_ARTIFACT_DIR"
          value = env.value
        }
      }
      dynamic "env" {
        for_each = var.app_base_url == "" ? [] : [var.app_base_url]
        content {
          name  = "AF_APP_BASE_URL"
          value = env.value
        }
      }

      # Who may sign in. Set for every value of the variable EXCEPT null.
      #
      # Read the condition carefully, because the obvious simplification of it
      # is the bug this deployment already shipped once. The application reads
      # an unset variable as "open to every GitHub account" and an EMPTY one as
      # "nobody". So a dynamic block keyed on the list being empty would turn
      # the most restrictive intent into the least restrictive deployment.
      #
      # It is keyed on null instead, which is a different value from an empty
      # list in Terraform and is the only way to say "everybody" here. An empty
      # list still renders `AF_SIGNIN_ALLOWLIST=""` and still closes the plane
      # to everyone, exactly as before.
      dynamic "env" {
        for_each = var.signin_allowlist == null ? [] : [1]
        content {
          name  = "AF_SIGNIN_ALLOWLIST"
          value = join(",", var.signin_allowlist)
        }
      }

      # What the ones it turns away see. Unset means the refusal page has
      # nowhere to send anybody, which is correct for an installation whose
      # operator has their own way of being asked, so it is a dynamic block
      # rather than always set: an empty string here would be a link to nothing.
      dynamic "env" {
        for_each = var.signup_url == "" ? [] : [var.signup_url]
        content {
          name  = "AF_SIGNUP_URL"
          value = env.value
        }
      }

      # Whether signing in ends somewhere. Always set, both ways, because the
      # value a reader of the revision needs is the answer rather than the
      # absence of a question, and the application's "1 or 0 or unset" grammar
      # accepts an explicit 0.
      env {
        name  = "AF_SELF_SERVE_SIGNUP"
        value = var.self_serve_signup ? "1" : "0"
      }

      dynamic "env" {
        for_each = var.azure_openai_endpoint == "" ? [] : [var.azure_openai_endpoint]
        content {
          name  = "AF_AZURE_OPENAI_ENDPOINT"
          value = env.value
        }
      }

      dynamic "env" {
        for_each = var.azure_openai_deployment == "" ? [] : [var.azure_openai_deployment]
        content {
          name  = "AF_AZURE_OPENAI_DEPLOYMENT"
          value = env.value
        }
      }

      dynamic "env" {
        for_each = var.azure_openai_secret_name == "" ? [] : [var.azure_openai_secret_name]
        content {
          name        = "AF_AZURE_OPENAI_KEY"
          secret_name = env.value
        }
      }

      dynamic "env" {
        for_each = var.workflow_daily_limit == "" ? [] : [var.workflow_daily_limit]
        content {
          name  = "AF_WORKFLOW_DAILY_LIMIT"
          value = env.value
        }
      }

      dynamic "env" {
        for_each = var.cms_anthropic_secret_name == "" ? [] : [var.cms_anthropic_secret_name]
        content {
          name        = "AF_CMS_ANTHROPIC_API_KEY"
          secret_name = env.value
        }
      }

      # Both or neither. The application refuses to start on one of the two,
      # so a single switch emits the pair. See web/apps/api/src/analytics/agentrail.ts
      # for the allowlist that bounds what this reports.
      dynamic "env" {
        for_each = var.agentrail_enabled ? [1] : []
        content {
          name        = "AF_AGENTRAIL_SECRET"
          secret_name = "agentrail-secret"
        }
      }
      dynamic "env" {
        for_each = var.agentrail_enabled ? [1] : []
        content {
          name        = "AF_AGENTRAIL_HASH_KEY"
          secret_name = "agentrail-hash-key"
        }
      }

      dynamic "env" {
        for_each = var.provider_key_secret_enabled ? [1] : []
        content {
          name        = "AF_PROVIDER_KEY_SECRET"
          secret_name = "provider-key-secret"
        }
      }

      # The rotation set, and the version new keys are sealed under. Both absent
      # on an installation that has never rotated, which is the state where one
      # key needs no version stated.
      #
      # These two are what make replacing the sealing secret possible at all:
      # the app holds the old key and the new one at once, so the rows that were
      # there keep opening while `af-control-plane-backup reseal` moves them.
      # Removing the OLD key is the last step and the proof, which is why
      # provider_key_secret_enabled can go false at the end of a rotation
      # without the feature going with it.
      dynamic "env" {
        for_each = var.provider_key_secrets_name == "" ? [] : [1]
        content {
          name        = "AF_PROVIDER_KEY_SECRETS"
          secret_name = var.provider_key_secrets_name
        }
      }
      dynamic "env" {
        for_each = var.provider_key_version == "" ? [] : [var.provider_key_version]
        content {
          name  = "AF_PROVIDER_KEY_VERSION"
          value = env.value
        }
      }

      # All three together. The application refuses a half-configured App at
      # start-up, so a block that set two of these would stop the container
      # rather than degrade, which is the behaviour we want and not a state to
      # deploy into on purpose.
      dynamic "env" {
        for_each = var.github_app_id == "" ? [] : [var.github_app_id]
        content {
          name  = "AF_GITHUB_APP_ID"
          value = env.value
        }
      }
      dynamic "env" {
        for_each = var.github_app_id == "" ? [] : [1]
        content {
          name        = "AF_GITHUB_APP_PRIVATE_KEY"
          secret_name = "github-app-private-key"
        }
      }
      dynamic "env" {
        for_each = var.github_app_id == "" ? [] : [1]
        content {
          name        = "AF_GITHUB_APP_WEBHOOK_SECRET"
          secret_name = "github-app-webhook-secret"
        }
      }

      # -------------------------------------------------------------------
      # THE OPERATOR PORTAL.
      #
      # A separate credential rather than a privilege on the application's own
      # role: `antifailure_admin` holds BYPASSRLS, and BYPASSRLS is an
      # ATTRIBUTE, which membership does not carry. That is what makes the wall
      # hold. The application role cannot be granted its way across it.
      #
      # Both blocks are dynamic on the same switch and they are the clearest
      # case in this file where empty is not a quieter version of unset. Unset
      # means "no operator portal", which the application says at startup and
      # every /admin route repeats by name. An empty AF_ADMIN_DATABASE_URL is a
      # connection string with no host, and the pool is awaited at start-up, so
      # it would stop the container. An empty AF_ADMIN_POOL_MAX is worse than
      # either, and it is the reason this pair is called out: the application
      # reads it as `Number(value ?? 4)`, so unset is four and empty is
      # Number('') -- a pool of ZERO, which is a portal that hangs on its first
      # query rather than one that says it is not configured.
      dynamic "env" {
        for_each = var.operator_portal_enabled ? [1] : []
        content {
          name        = "AF_ADMIN_DATABASE_URL"
          secret_name = "admin-database-url"
        }
      }
      dynamic "env" {
        for_each = var.operator_portal_enabled ? [var.admin_pool_max] : []
        content {
          name  = "AF_ADMIN_POOL_MAX"
          value = tostring(env.value)
        }
      }

      # -------------------------------------------------------------------
      # ANALYTICS.
      #
      # The secret is dynamic on its own switch because unset is a real and
      # supported answer -- "recording nothing", said out loud at startup -- and
      # an empty value is not: the application requires exactly 64 hex
      # characters and stops at startup on any other length.
      dynamic "env" {
        for_each = var.analytics_enabled ? [1] : []
        content {
          name        = "AF_ANALYTICS_SURROGATE_SECRET"
          secret_name = "analytics-surrogate-secret"
        }
      }

      # Who may READ the dashboard, which is a separate decision from whether
      # anything is recorded: an installation can record without granting the
      # dashboard to anybody. Dynamic, and safe in the direction that matters,
      # because unset and empty BOTH mean nobody here. There is no value that
      # opens it.
      dynamic "env" {
        for_each = var.analytics_operator_org == "" ? [] : [var.analytics_operator_org]
        content {
          name  = "AF_ANALYTICS_OPERATOR_ORG"
          value = env.value
        }
      }

      # How long raw analytics events are kept. Null keeps them forever, which
      # is the default because retention is an operator's decision, and an empty
      # string is not a number of days -- the rollup refuses it by name.
      dynamic "env" {
        for_each = var.analytics_retention_days == null ? [] : [var.analytics_retention_days]
        content {
          name  = "AF_ANALYTICS_RETENTION_DAYS"
          value = tostring(env.value)
        }
      }

      # The grouped store of the control plane's own failures.
      #
      # Emitted only when it is being turned OFF, because on is the image's
      # default and an env var restating a default is one more place for the two
      # to disagree. The variable is a bool rather than the string the process
      # reads, so a deployment cannot half turn it off with a spelling the
      # process does not recognise.
      dynamic "env" {
        for_each = var.failure_store ? [] : ["off"]
        content {
          name  = "AF_FAILURE_STORE"
          value = env.value
        }
      }

      # How long a grouped failure survives past its LAST occurrence. Null takes
      # the image's default of 30 days, for the same reason as above.
      dynamic "env" {
        for_each = var.failure_retention_days == null ? [] : [var.failure_retention_days]
        content {
          name  = "AF_FAILURE_RETENTION_DAYS"
          value = tostring(env.value)
        }
      }

      # Every origin the marketing site is served from, for the beacon, the
      # enterprise lead form and the careers application form.
      #
      # Dynamic, and this one is worth checking rather than assuming, because it
      # is a CORS decision and the dangerous default would be permissive. It is
      # not: the application compares the arriving Origin against these values
      # for exact equality and refuses when none matches, so unset and empty
      # both refuse every beacon and neither reflects whatever Origin arrives.
      # Absent is the safe end.
      #
      # SEVERAL ORIGINS TRAVEL IN THIS ONE VARIABLE, comma separated, and the
      # module does nothing to the string. AF_SITE_ORIGIN is what the process
      # parses and var.site_origin is what an operator writes, and them being the
      # same bytes means there is no translation here to get wrong. A single
      # origin with no comma parses to a list of one, so an installation that
      # already sets this needs no change. A second variable would have been a
      # second chance to configure the beacon and the forms differently, which
      # presents as one form failing with a network error on a site whose
      # analytics work.
      dynamic "env" {
        for_each = var.site_origin == "" ? [] : [var.site_origin]
        content {
          name  = "AF_SITE_ORIGIN"
          value = env.value
        }
      }

      # The PostHog proxy, and the process's own reporting to PostHog. Both were
      # documented and read by the application before any apply of this module
      # could set them; tools/wirecheck found the gap. Absent is the safe end
      # for both: no region mounts no proxy, so a site configured to send
      # analytics here is answered 404 rather than reaching a vendor this
      # installation did not choose, and no key reports nothing.
      dynamic "env" {
        for_each = var.posthog_region == "" ? [] : [var.posthog_region]
        content {
          name  = "AF_POSTHOG_REGION"
          value = env.value
        }
      }

      dynamic "env" {
        for_each = var.posthog_project_key == "" ? [] : [var.posthog_project_key]
        content {
          name  = "AF_POSTHOG_PROJECT_KEY"
          value = env.value
        }
      }

      # -------------------------------------------------------------------
      # The GitHub App's public install address, which is a different variable
      # from the App itself and is why it was missed.
      #
      # Its absence is what hid both actions on the "No organization yet"
      # screen. Dynamic, because the application validates the address and stops
      # at startup on anything that is not an
      # https://github.com/apps/<slug>/installations/new URL, so an empty string
      # would take the container down rather than turn a button off. Unset is
      # the supported "not configured": the person is told so and is still
      # offered "Check my GitHub membership", which never depended on it.
      dynamic "env" {
        for_each = var.github_app_install_url == "" ? [] : [var.github_app_install_url]
        content {
          name  = "AF_GITHUB_APP_INSTALL_URL"
          value = env.value
        }
      }

      # Where the GitHub API lives, for GitHub Enterprise Server. Dynamic
      # because the application passes this straight through as the API base
      # when it is set: an empty string would be a base URL that resolves
      # nowhere, where unset is the documented https://api.github.com.
      dynamic "env" {
        for_each = var.github_api_base == "" ? [] : [var.github_api_base]
        content {
          name  = "AF_GITHUB_API_BASE"
          value = env.value
        }
      }

      # -------------------------------------------------------------------
      # SIGNING IN WITH A LINK, and inviting somebody who is not in your GitHub
      # organization. Both of these are the same three variables.
      #
      # All three on one switch, deliberately, and it is the same shape the
      # GitHub App's three blocks have above and for the same reason: the
      # application exits at startup when it can see one or two of them, because
      # two of three is a link that goes nowhere or mail that cannot be sent.
      # A block that could emit AF_MAIL_FROM without AF_PUBLIC_URL would not
      # degrade, it would stop the container. The precondition below refuses
      # that combination at PLAN time instead, where it is a review comment.
      dynamic "env" {
        for_each = var.mail_from == "" ? [] : [1]
        content {
          name        = "AF_RESEND_API_KEY"
          secret_name = "resend-api-key"
        }
      }
      dynamic "env" {
        for_each = var.mail_from == "" ? [] : [var.mail_from]
        content {
          name  = "AF_MAIL_FROM"
          value = env.value
        }
      }
      dynamic "env" {
        for_each = var.mail_from == "" ? [] : [var.public_url]
        content {
          name  = "AF_PUBLIC_URL"
          value = env.value
        }
      }

      # Where an enterprise lead is announced.
      #
      # Dynamic on its own value rather than on the mail switch, and the
      # difference matters. Gating it on mail_from would silently DROP an
      # address somebody set, leaving them with "nobody is mailed" and no
      # explanation. The precondition below refuses the combination instead, so
      # the address is either delivered with a mailer behind it or the plan says
      # why not.
      dynamic "env" {
        for_each = var.lead_notify_email == "" ? [] : [var.lead_notify_email]
        content {
          name  = "AF_LEAD_NOTIFY_EMAIL"
          value = env.value
        }
      }

      # The name in a sign-in link's subject line, for a white-labelled
      # deployment. Dynamic; the application already treats an empty string as
      # unset, and a subject line addressed from nothing is not an intent.
      dynamic "env" {
        for_each = var.product_name == "" ? [] : [var.product_name]
        content {
          name  = "AF_PRODUCT_NAME"
          value = env.value
        }
      }

      # -------------------------------------------------------------------
      # BILLING, on one switch for the same reason mail is.
      #
      # There is no AF_STRIPE_PRICE_ENTERPRISE block and there is not meant to
      # be one. Enterprise is arranged with a person, so no Stripe price exists
      # behind it; a plan with no price is not a misconfiguration, and checkout
      # refuses that plan by name rather than reaching Stripe with an empty
      # price id.
      dynamic "env" {
        for_each = var.stripe_price_team == "" ? [] : [1]
        content {
          name        = "AF_STRIPE_SECRET_KEY"
          secret_name = "stripe-secret-key"
        }
      }
      dynamic "env" {
        for_each = var.stripe_price_team == "" ? [] : [1]
        content {
          name        = "AF_STRIPE_WEBHOOK_SECRET"
          secret_name = "stripe-webhook-secret"
        }
      }
      dynamic "env" {
        for_each = var.stripe_price_team == "" ? [] : [var.stripe_price_team]
        content {
          name  = "AF_STRIPE_PRICE_TEAM"
          value = env.value
        }
      }

      # -------------------------------------------------------------------
      # THE ENTERPRISE EDITION, all four on one switch.
      #
      # Measured rather than read off the code, against the entry point with
      # every one of these present, absent and wrong: without AF_EE_SSO_KEY the
      # process exits before it listens, whatever the licence says, and a
      # licence with no AF_ORG or no trusted key is refused at start-up. So the
      # four arrive together or not at all, and the precondition below refuses
      # a tfvars file that switches the edition on without the two values.
      dynamic "env" {
        for_each = var.enterprise_edition ? [1] : []
        content {
          name        = "AF_EE_SSO_KEY"
          secret_name = "ee-sso-key"
        }
      }
      dynamic "env" {
        for_each = var.enterprise_edition ? [1] : []
        content {
          name        = "AF_LICENSE_KEY"
          secret_name = "license-key"
        }
      }
      dynamic "env" {
        for_each = var.enterprise_edition ? [var.license_org] : []
        content {
          name  = "AF_ORG"
          value = env.value
        }
      }
      dynamic "env" {
        for_each = var.enterprise_edition ? [var.license_public_keys] : []
        content {
          name  = "AF_LICENSE_PUBLIC_KEYS"
          value = env.value
        }
      }

      # The plan gate on a control plane sold only to enterprise organizations.
      # Dynamic because any value other than `enterprise` stops the process, and
      # an empty string is one of those values.
      dynamic "env" {
        for_each = var.hosted_required_plan == "" ? [] : [var.hosted_required_plan]
        content {
          name  = "AF_HOSTED_REQUIRED_PLAN"
          value = env.value
        }
      }

      # Whoever runs this plane also decides each organization's plan.
      #
      # Dynamic, and this is the one place a bool could plausibly have been
      # emitted as "0" instead. It is not, because unset and "0" mean exactly
      # the same thing to the application -- both parse to false -- so an
      # always-set block would buy nothing and would put a variable in the
      # template that the precondition below has to reason about anyway.
      dynamic "env" {
        for_each = var.operator_sets_plan ? [1] : []
        content {
          name  = "AF_OPERATOR_SETS_PLAN"
          value = "1"
        }
      }

      dynamic "env" {
        for_each = var.github_redeliver == "" ? [] : [var.github_redeliver]
        content {
          name  = "AF_GITHUB_REDELIVER"
          value = env.value
        }
      }

      # Model prices, added to the built-in defaults rather than replacing them.
      # Dynamic; the application treats blank as "use the defaults", so an empty
      # block would say the same thing at more length.
      dynamic "env" {
        for_each = var.model_prices == "" ? [] : [var.model_prices]
        content {
          name  = "AF_MODEL_PRICES"
          value = env.value
        }
      }

      # Liveness only, and only because /health is a static literal in the
      # application that never touches the database. It answers "is the process
      # up" and is not allowed to imply more, so readiness is a TCP check.
      liveness_probe {
        transport               = "HTTP"
        port                    = 8080
        path                    = "/health"
        initial_delay           = 10
        interval_seconds        = 30
        failure_count_threshold = 3
      }

      readiness_probe {
        transport = "TCP"
        port      = 8080
        # Azure's default is three good answers ten seconds apart, so every
        # deploy waited half a minute on a server that was already listening.
        # One is enough here, because deploy/cd/health-gate.sh asks the revision
        # which commit it serves before any traffic moves to it.
        interval_seconds        = 2
        success_count_threshold = 1
        failure_count_threshold = 5
      }
    }
  }

  tags = var.tags

  # Terraform owns the shape of this app; the deploy pipeline owns which build
  # is in it and how much traffic that build has.
  #
  # Without this, the two fight. Every `terraform apply` would reset the image
  # to var.image_tag and hand 100 percent of traffic back to whatever that
  # resolves to, silently undoing the last deploy, and the next deploy would
  # show up as drift in the next plan. Splitting ownership at this line is what
  # lets both run on their own schedule.
  #
  # THE COST OF THE SPLIT, which has already caught us once. This app runs in
  # Multiple revision mode, so a change to the template below creates a new
  # revision, and traffic is not ours to move. The new revision comes up at zero
  # percent, terraform reports a successful apply, and production keeps serving
  # the old one. Add an environment variable here and the application does not
  # see it until somebody deploys. Check what is actually serving after an apply
  # that touched the template; the self-hosting guide has the two commands.
  #
  # WHY THE NEW REVISION GETS NOTHING, since the obvious reading is wrong.
  # Ignoring an attribute does not mean omitting it. Terraform sends a traffic
  # block either way, and this line decides which one: the value refreshed from
  # Azure rather than the one written below. The block below asks for
  # latest_revision = true at 100 percent; Azure, after any deploy, holds a pin
  # naming one revision. The apply puts back the arrangement it just read, and
  # the revision it is creating is not in that arrangement, so it gets zero.
  #
  # THE STORED STATE FILE IS A STALE COPY OF THAT, and it stays stale because
  # this line is what stops Terraform caring. A plan and an apply refresh, so
  # they act on the current value; `terraform state show` and `state pull` read
  # the stored one and do not. On this deployment the stored file named a
  # revision that had already been DEACTIVATED while the plan's own view named
  # the one actually serving. Neither is a fault to repair. It means only this:
  # do not ask Terraform what is serving, and do not read an empty plan as an
  # answer either, because the attribute that would say so is this one. Ask
  # Azure.
  #
  # If this line is ever REMOVED, the consequence is the opposite of what the
  # stale file suggests. The stored suffix is not what would take effect, the
  # configuration is: latest_revision = true wins, traffic follows the newest
  # revision automatically, every apply puts its own revision straight into
  # service with no chance to probe it, and each apply undoes the pin the deploy
  # sets. That is a deliberate change to how releases work, not a tidy-up.
  lifecycle {
    ignore_changes = [
      template[0].container[0].image,
      ingress[0].traffic_weight,
      # ingress[0].custom_domain is NOT here, and it was, until `terraform
      # validate` pointed out that the attribute is computed by the provider
      # and cannot be set in configuration, so ignoring it does nothing.
      # azurerm_container_app_custom_domain in domain.tf owns the binding and
      # this resource reads it back. Older provider versions made it
      # configurable, which is why every example on the internet ignores it.
    ]

    # THE CONNECTION ARITHMETIC, CHECKED AT PLAN TIME.
    #
    # Three numbers in this file multiply into a fourth that nothing used to
    # compute: replicas times pool_max is a demand on the database, and
    # database.tf knows the supply. Staging ran for weeks with a shape that
    # only fit because the app never scaled, and the first thing that pushed
    # it over was not traffic at all.
    #
    # This fails the PLAN, which is the point: a number that cannot fit should
    # be a review comment on a pull request, not a 503 at the next peak.
    # deploy/cd/deploy.sh checks the measured version of the same arithmetic
    # after every deploy, because a plan cannot see how many revisions the
    # platform is actually running.
    precondition {
      condition = (
        local.usable_connections == 0 ||
        local.peak_app_connections + local.tool_connections <= local.usable_connections
      )
      error_message = "This app can open ${local.peak_app_connections} connections (max_replicas ${var.max_replicas} plus one rollback revision at min_replicas ${var.min_replicas}, each holding ${local.per_replica_connections}: a pool of ${var.pool_max}${var.operator_portal_enabled ? " and an operator pool of ${var.admin_pool_max}" : ""}) and ${var.database_sku} hands an ordinary role only ${local.usable_connections}, with ${local.tool_connections} of those spoken for by the bootstrap job, the maintenance job, break-glass and backup. Lower pool_max${var.operator_portal_enabled ? " or admin_pool_max" : ""}, lower max_replicas, or move to a SKU with more max_connections."
    }

    # THE CONTRADICTIONS THE APPLICATION EXITS ON, CAUGHT AT PLAN TIME INSTEAD.
    #
    # Each of the three below is already refused by the control plane at
    # start-up, with `process.exit(2)` and a message naming the variables. That
    # is the right behaviour and it is not enough here, because of the cost this
    # file's lifecycle block spells out just above: a template change creates a
    # revision at ZERO percent traffic. So a tfvars file carrying one of these
    # combinations applies cleanly, terraform reports success, the new revision
    # crash-loops where nobody is looking, and production keeps serving the old
    # build until somebody deploys and the deploy gate finally fails.
    #
    # A configuration that cannot start should be a review comment on a pull
    # request, which is exactly the argument the connection arithmetic above
    # makes for itself.

    precondition {
      condition = alltrue([
        var.azure_openai_endpoint == "",
        var.azure_openai_deployment == "",
        var.azure_openai_secret_name == "",
        ]) || (
        can(regex("(?i)^https://[a-z0-9.-]+/?$", trimspace(var.azure_openai_endpoint))) &&
        trimspace(var.azure_openai_deployment) != "" &&
        trimspace(var.azure_openai_secret_name) != ""
      )
      error_message = "Set azure_openai_endpoint (HTTPS origin), azure_openai_deployment and azure_openai_secret_name together or leave all three empty."
    }

    precondition {
      condition = var.workflow_daily_limit == "" || try(
        can(regex("^[0-9]+$", var.workflow_daily_limit)) &&
        tonumber(var.workflow_daily_limit) >= 1 && tonumber(var.workflow_daily_limit) <= 2147483647,
      false)
      error_message = "workflow_daily_limit must be empty or a positive 32-bit integer."
    }

    # Mail is three variables and the application refuses two of them.
    precondition {
      condition     = var.mail_from == "" || var.public_url != ""
      error_message = "mail_from is set and public_url is empty, so this deployment would set AF_MAIL_FROM and AF_RESEND_API_KEY without AF_PUBLIC_URL. The control plane exits at start-up on a half-configured mailer, because two of the three is a link that goes nowhere or mail that cannot be sent. Set public_url to the origin a browser reaches this deployment on, or clear mail_from to turn the path off."
    }

    # A lead notification nobody receives.
    #
    # Not a start-up refusal in the application, which records the lead and
    # prints that the address CANNOT be told. That is the right runtime
    # behaviour and it is a poor deploy-time one: the sentence scrolls past in a
    # log and the deployment goes on believing it announces leads.
    precondition {
      condition     = var.lead_notify_email == "" || var.mail_from != ""
      error_message = "lead_notify_email is set and mail_from is empty, so this deployment would name an address it has no mailer to reach. Enterprise leads are still recorded and readable with `af-control-plane-backup leads`; set mail_from to announce them, or clear lead_notify_email."
    }

    # A plan gate nobody can satisfy.
    precondition {
      condition     = contains(["", "enterprise"], var.hosted_required_plan) && (var.hosted_required_plan == "" || var.stripe_price_team != "")
      error_message = "hosted_required_plan is ${jsonencode(var.hosted_required_plan)}. It must be `enterprise` or empty, and setting it requires billing, which means stripe_price_team and the two Stripe secrets in the vault. The control plane exits at start-up on either mistake: an organization on a plane with a gate it cannot buy its way past is locked out of the product."
    }

    # An enterprise edition that cannot read its own licence.
    #
    # Both halves are start-up refusals in the entry point, exit 2, measured:
    # "AF_LICENSE_KEY is set and AF_ORG is not" and "this installation carries
    # no licence signing keys". The licence reference itself is not checked
    # here, because its value lives in the vault and a plan must not read it.
    precondition {
      condition     = !var.enterprise_edition || (trimspace(var.license_org) != "" && trimspace(var.license_public_keys) != "")
      error_message = "enterprise_edition is true and license_org or license_public_keys is empty. The enterprise entry point refuses at start-up a licence it has no organization to compare against or no key to verify, so this revision would never listen. Set both, or turn enterprise_edition off for a deployment that runs the community image."
    }

    # A plan that can be granted by hand is not a plan anybody has to buy.
    precondition {
      condition     = !var.operator_sets_plan || (var.stripe_price_team == "" && var.hosted_required_plan == "")
      error_message = "operator_sets_plan is true on an installation that takes payment. A plan that can be granted by hand is not a plan anybody has to buy, and the control plane exits at start-up on the combination. Unset it, or clear stripe_price_team and hosted_required_plan."
    }
  }

  # The application must not start before its database is usable. Without this
  # the first revision comes up against a schema that does not exist yet and
  # against a role with no grants, which is a CrashLoop whose cause is an
  # ordering rather than a bug.
  depends_on = [azurerm_container_app_job.bootstrap]
}
