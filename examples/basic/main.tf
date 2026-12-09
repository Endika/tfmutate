terraform {
  required_version = ">= 1.6"
}

variable "name" {
  type        = string
  description = "Resource name."

  validation {
    condition     = length(var.name) >= 3
    error_message = "name must have at least 3 characters."
  }

  validation {
    condition     = length(var.name) > 0
    error_message = "name must not be empty."
  }
}

variable "replicas" {
  type        = number
  description = "Number of replicas."
  default     = 1

  validation {
    condition     = var.replicas >= 1 && var.replicas <= 10
    error_message = "replicas must be between 1 and 10."
  }
}

variable "environment" {
  type        = string
  description = "Deployment environment."
  default     = "dev"

  validation {
    condition     = contains(["dev", "prod"], var.environment)
    error_message = "environment must be dev or prod."
  }
}

resource "terraform_data" "this" {
  input = {
    name        = var.name
    replicas    = var.replicas
    environment = var.environment
  }
}

output "id" {
  description = "Identifier of the resource."
  value       = terraform_data.this.id
}
