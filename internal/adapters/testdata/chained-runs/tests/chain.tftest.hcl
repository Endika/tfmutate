run "setup" {
  command = plan
  variables { n = 2 }
}
run "uses_setup" {
  command = plan
  variables { n = run.setup.double }
  assert {
    condition     = output.double == 8
    error_message = "x"
  }
}
run "rejects_zero" {
  command = plan
  variables { n = 0 }
  expect_failures = [var.n]
}
