variable "n" {
  type = number
  validation {
    condition     = var.n > 0
    error_message = "positive"
  }
}
output "double" { value = var.n * 2 }
