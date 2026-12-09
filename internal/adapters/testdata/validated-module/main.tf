variable "name" {
  type = string

  validation {
    condition     = length(var.name) > 2
    error_message = "name must have at least 3 characters"
  }
}

output "name" {
  value = var.name
}
