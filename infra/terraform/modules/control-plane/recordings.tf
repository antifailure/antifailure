resource "azurerm_storage_account" "recordings" {
  count                           = var.recordings_share_enabled ? 1 : 0
  name                            = substr(replace("${var.name}recordings", "-", ""), 0, 24)
  resource_group_name             = var.resource_group_name
  location                        = var.location
  account_tier                    = "Standard"
  account_kind                    = "StorageV2"
  account_replication_type        = "LRS"
  public_network_access_enabled   = false
  allow_nested_items_to_be_public = false
  https_traffic_only_enabled      = true
  min_tls_version                 = "TLS1_2"
  # Container Apps needs the account key to mount an SMB share.
  shared_access_key_enabled = true
  tags                      = var.tags

  network_rules {
    default_action = "Deny"
    bypass         = ["AzureServices"]
  }

  share_properties {
    retention_policy {
      days = var.recordings_backup_days
    }
  }
}

resource "azurerm_storage_share" "recordings" {
  count              = var.recordings_share_enabled ? 1 : 0
  name               = "recordings"
  storage_account_id = azurerm_storage_account.recordings[0].id
  quota              = var.recordings_share_quota_gb
}

resource "azurerm_subnet" "recordings" {
  count                = var.recordings_share_enabled ? 1 : 0
  name                 = "recordings"
  resource_group_name  = var.resource_group_name
  virtual_network_name = azurerm_virtual_network.this.name
  # Apps takes the first sixteen blocks and Postgres takes block 16.
  address_prefixes = [cidrsubnet(var.vnet_cidr, 8, 17)]
}

resource "azurerm_private_dns_zone" "recordings" {
  count               = var.recordings_share_enabled ? 1 : 0
  name                = "privatelink.file.core.windows.net"
  resource_group_name = var.resource_group_name
  tags                = var.tags
}

resource "azurerm_private_dns_zone_virtual_network_link" "recordings" {
  count                 = var.recordings_share_enabled ? 1 : 0
  name                  = "${var.name}-recordings-link"
  resource_group_name   = var.resource_group_name
  private_dns_zone_name = azurerm_private_dns_zone.recordings[0].name
  virtual_network_id    = azurerm_virtual_network.this.id
  registration_enabled  = false
  tags                  = var.tags
}

resource "azurerm_private_endpoint" "recordings" {
  count               = var.recordings_share_enabled ? 1 : 0
  name                = "${var.name}-recordings"
  location            = var.location
  resource_group_name = var.resource_group_name
  subnet_id           = azurerm_subnet.recordings[0].id
  tags                = var.tags

  private_service_connection {
    name                           = "recordings"
    private_connection_resource_id = azurerm_storage_account.recordings[0].id
    subresource_names              = ["file"]
    is_manual_connection           = false
  }

  private_dns_zone_group {
    name                 = "recordings"
    private_dns_zone_ids = [azurerm_private_dns_zone.recordings[0].id]
  }
}

resource "azurerm_container_app_environment_storage" "recordings" {
  count                        = var.recordings_share_enabled ? 1 : 0
  name                         = "recordings"
  container_app_environment_id = azurerm_container_app_environment.this.id
  account_name                 = azurerm_storage_account.recordings[0].name
  access_key                   = azurerm_storage_account.recordings[0].primary_access_key
  share_name                   = azurerm_storage_share.recordings[0].name
  access_mode                  = "ReadWrite"
  depends_on                   = [azurerm_private_endpoint.recordings, azurerm_private_dns_zone_virtual_network_link.recordings]
}

resource "azurerm_recovery_services_vault" "recordings" {
  count               = var.recordings_share_enabled ? 1 : 0
  name                = "${var.name}-recordings"
  location            = var.location
  resource_group_name = var.resource_group_name
  sku                 = "Standard"
  tags                = var.tags
}

resource "azurerm_backup_container_storage_account" "recordings" {
  count               = var.recordings_share_enabled ? 1 : 0
  resource_group_name = var.resource_group_name
  recovery_vault_name = azurerm_recovery_services_vault.recordings[0].name
  storage_account_id  = azurerm_storage_account.recordings[0].id
}

resource "azurerm_backup_policy_file_share" "recordings" {
  count               = var.recordings_share_enabled ? 1 : 0
  name                = "recordings-daily"
  resource_group_name = var.resource_group_name
  recovery_vault_name = azurerm_recovery_services_vault.recordings[0].name
  timezone            = "UTC"

  backup {
    frequency = "Daily"
    time      = "02:00"
  }

  retention_daily {
    count = var.recordings_backup_days
  }
}

resource "azurerm_backup_protected_file_share" "recordings" {
  count                     = var.recordings_share_enabled ? 1 : 0
  resource_group_name       = var.resource_group_name
  recovery_vault_name       = azurerm_recovery_services_vault.recordings[0].name
  source_storage_account_id = azurerm_backup_container_storage_account.recordings[0].storage_account_id
  source_file_share_name    = azurerm_storage_share.recordings[0].name
  backup_policy_id          = azurerm_backup_policy_file_share.recordings[0].id
}
