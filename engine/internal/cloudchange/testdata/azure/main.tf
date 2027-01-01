variable "location" {
  default = "westeurope"
}

resource "azurerm_postgresql_flexible_server" "main" {
  name                          = "shop-db"
  resource_group_name           = "shop"
  location                      = var.location
  version                       = "16"
  sku_name                      = "GP_Standard_D4s_v3"
  storage_mb                    = 65536
  backup_retention_days         = 14
  public_network_access_enabled = false
}

resource "azurerm_postgresql_flexible_server_firewall_rule" "office" {
  name             = "office"
  server_id        = azurerm_postgresql_flexible_server.main.id
  start_ip_address = "203.0.113.7"
  end_ip_address   = "203.0.113.7"
}

resource "azurerm_network_security_rule" "db" {
  name                       = "db"
  direction                  = "Inbound"
  access                     = "Allow"
  protocol                   = "Tcp"
  destination_port_range     = "5432"
  source_address_prefix      = "10.0.0.0/16"
  destination_address_prefix = "*"
}

resource "azurerm_storage_account" "files" {
  name                     = "shopfiles"
  resource_group_name      = "shop"
  location                 = var.location
  account_tier             = "Standard"
  account_replication_type = "GRS"
}

resource "azurerm_storage_container" "uploads" {
  name                  = "uploads"
  storage_account_id    = azurerm_storage_account.files.id
  container_access_type = "private"
}

resource "azurerm_container_app" "web" {
  name = "web"
  secret {
    name                = "stripe"
    key_vault_secret_id = "https://shop.vault.azure.net/secrets/stripe"
  }
  template {
    min_replicas = 2
    container {
      name   = "web"
      image  = "example/web:1.2.0"
      cpu    = 0.5
      memory = "1Gi"
      env {
        name  = "DATABASE_HOST"
        value = "shop-db.postgres.database.azure.com"
      }
      env {
        name        = "STRIPE_KEY"
        secret_name = "stripe"
      }
      liveness_probe {
        transport = "HTTP"
        port      = 3000
        path      = "/healthz"
      }
    }
  }
  ingress {
    external_enabled = true
    target_port      = 3000
  }
}
