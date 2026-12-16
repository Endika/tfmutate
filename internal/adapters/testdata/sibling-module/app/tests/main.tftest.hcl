run "doubles" {
  command = plan

  variables {
    n = 2
  }

  assert {
    condition     = output.doubled == 4
    error_message = "doubled should be 4"
  }
}
