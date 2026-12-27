resource "google_sql_database_instance" "main" {
  name                = "shop"
  region              = "europe-west1"
  database_version    = "POSTGRES_16"
  deletion_protection = true
  settings {
    tier = "db-custom-4-15360"
    backup_configuration {
      enabled = true
    }
    ip_configuration {
      ipv4_enabled = true
      authorized_networks {
        name  = "office"
        value = "203.0.113.7/32"
      }
    }
  }
}

resource "google_storage_bucket" "uploads" {
  name     = "shop-uploads"
  location = "EU"
}

resource "google_storage_bucket_iam_member" "reader" {
  bucket = google_storage_bucket.uploads.name
  role   = "roles/storage.objectViewer"
  member = "serviceAccount:shop@example.iam.gserviceaccount.com"
}

resource "google_compute_firewall" "db" {
  name    = "db"
  network = "main"
  allow {
    protocol = "tcp"
    ports    = ["5432"]
  }
  source_ranges = ["10.0.0.0/8"]
}

resource "google_cloud_run_v2_service" "web" {
  name     = "web"
  location = "europe-west1"
  template {
    scaling {
      min_instance_count = 2
    }
    containers {
      image = "example/web:1.2.0"
      ports {
        container_port = 3000
      }
      resources {
        limits = {
          cpu    = "1"
          memory = "1Gi"
        }
      }
      env {
        name  = "DATABASE_HOST"
        value = "10.0.0.3"
      }
      liveness_probe {
        http_get {
          path = "/healthz"
        }
      }
    }
  }
}

resource "google_cloud_run_v2_service_iam_member" "public" {
  name   = google_cloud_run_v2_service.web.name
  role   = "roles/run.invoker"
  member = "allUsers"
}
