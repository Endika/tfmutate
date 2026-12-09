variable "kms_key_id" {
  type    = string
  default = "k"
  validation {
    condition     = length(var.kms_key_id) > 0
    error_message = "empty"
  }
}

module "child" {
  source     = "./child"
  kms_key_id = var.kms_key_id
}

output "id" {
  value = module.child.id
}
