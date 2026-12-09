variable "kms_key_id" {
  type = string
}

output "id" {
  value = var.kms_key_id
}
