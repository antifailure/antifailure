variable "timeout_ms" {
  type = number
  validation {
    condition     = var.timeout_ms > 0 && var.timeout_ms <= 2000 && floor(var.timeout_ms) == var.timeout_ms
    error_message = "Use a whole number of milliseconds between 1 and 2000."
  }
}

output "gateway_timeout_ms" {
  value = var.timeout_ms
}
