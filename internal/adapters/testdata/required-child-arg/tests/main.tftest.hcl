run "ok" {
  command = plan
  assert {
    condition     = output.id == "k"
    error_message = "id"
  }
}

run "empty_rejected" {
  command = plan
  variables {
    kms_key_id = ""
  }
  expect_failures = [var.kms_key_id]
}
