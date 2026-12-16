variable "n" {
  type = number

  validation {
    condition     = var.n > 0
    error_message = "n must be positive"
  }
}

module "shared" {
  source = "../shared"
  n      = var.n
}

output "doubled" {
  value = module.shared.doubled
}
