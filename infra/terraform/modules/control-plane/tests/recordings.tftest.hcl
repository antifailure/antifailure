mock_provider "azurerm" {
  override_during = plan

  mock_data "azurerm_client_config" {
    defaults = {
      tenant_id       = "00000000-0000-0000-0000-000000000001"
      object_id       = "00000000-0000-0000-0000-000000000002"
      subscription_id = "00000000-0000-0000-0000-000000000003"
    }
  }

  mock_resource "azurerm_key_vault" {
    defaults = {
      id        = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/af-rec-test/providers/Microsoft.KeyVault/vaults/rec-test"
      vault_uri = "https://rec-test.vault.azure.net/"
    }
  }
}

mock_provider "random" {
  override_during = plan
}

variables {
  name                 = "rec-test"
  resource_group_name  = "af-rec-test"
  location             = "centralus"
  diagnostics_enabled  = false
  github_client_id     = "test-client"
  github_client_secret = "test-only-not-a-credential"
  github_redirect_uri  = "https://example.test/auth/github/callback"
  signin_allowlist     = []
  pool_max             = 1
}

run "database_by_default" {
  command = plan

  assert {
    condition = alltrue([
      length(azurerm_storage_account.recordings) == 0,
      length(azurerm_storage_share.recordings) == 0,
      length(azurerm_subnet.recordings) == 0,
      length(azurerm_private_dns_zone.recordings) == 0,
      length(azurerm_private_dns_zone_virtual_network_link.recordings) == 0,
      length(azurerm_private_endpoint.recordings) == 0,
      length(azurerm_container_app_environment_storage.recordings) == 0,
      length(azurerm_recovery_services_vault.recordings) == 0,
      length(azurerm_backup_container_storage_account.recordings) == 0,
      length(azurerm_backup_policy_file_share.recordings) == 0,
      length(azurerm_backup_protected_file_share.recordings) == 0,
      length(azurerm_container_app.this.template[0].volume) == 0,
      length(azurerm_container_app.this.template[0].container[0].volume_mounts) == 0,
    ])
    error_message = "The default deployment must have no recordings resources or mounts."
  }

  assert {
    condition = (
      one([for e in azurerm_container_app.this.template[0].container[0].env : e.value if e.name == "AF_ARTIFACT_ORG_QUOTA_MIB"]) == "256" &&
      !contains(azurerm_container_app.this.template[0].container[0].env[*].name, "AF_ARTIFACT_DIR")
    )
    error_message = "Postgres must keep its existing quota."
  }
}

run "private_share" {
  command = plan

  variables {
    recordings_share_enabled = true
  }

  assert {
    condition = (
      one(azurerm_container_app.this.template[0].volume).storage_type == "AzureFile" &&
      one(azurerm_container_app.this.template[0].container[0].volume_mounts).path == "/recordings" &&
      one([for e in azurerm_container_app.this.template[0].container[0].env : e.value if e.name == "AF_ARTIFACT_DIR"]) == "/recordings" &&
      !contains(azurerm_container_app.this.template[0].container[0].env[*].name, "AF_ARTIFACT_ORG_QUOTA_MIB")
    )
    error_message = "The API must write to the mount with the plan limit."
  }

  assert {
    condition = (
      !azurerm_storage_account.recordings[0].public_network_access_enabled &&
      azurerm_container_app_environment_storage.recordings[0].access_mode == "ReadWrite" &&
      azurerm_storage_share.recordings[0].quota == 1024 &&
      azurerm_backup_policy_file_share.recordings[0].retention_daily[0].count == 14 &&
      length(azurerm_backup_protected_file_share.recordings) == 1
    )
    error_message = "The private share must have a daily backup."
  }
}
