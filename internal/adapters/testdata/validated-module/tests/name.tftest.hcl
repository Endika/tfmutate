run "valid" {
  command = plan

  variables {
    name = "abc"
  }
}

run "too_short" {
  command = plan

  variables {
    name = "a"
  }

  expect_failures = [var.name]
}
