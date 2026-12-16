variables {
  name = "demo"
}

run "valid_defaults" {
  command = plan
}

run "name_at_minimum_length" {
  command = plan

  variables {
    name = "abc"
  }
}

run "name_too_short" {
  command = plan

  variables {
    name = "ab"
  }

  expect_failures = [var.name]
}

run "replicas_zero" {
  command = plan

  variables {
    replicas = 0
  }

  expect_failures = [var.replicas]
}

run "replicas_at_maximum" {
  command = plan

  variables {
    replicas = 10
  }
}

run "replicas_too_many" {
  command = plan

  variables {
    replicas = 11
  }

  expect_failures = [var.replicas]
}

run "environment_prod" {
  command = plan

  variables {
    environment = "prod"
  }
}

run "environment_unknown" {
  command = plan

  variables {
    environment = "staging"
  }

  expect_failures = [var.environment]
}
