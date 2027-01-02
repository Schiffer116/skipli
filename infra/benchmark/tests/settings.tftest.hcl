# Plans against substitutes for the providers, so this needs no AWS access.
mock_provider "aws" {
  mock_data "aws_iam_policy_document" {
    defaults = { json = "{}" }
  }
  mock_data "aws_ec2_instance_type_offerings" {
    defaults = { locations = ["zone-a"] }
  }
}
mock_provider "archive" {}
mock_provider "random" {}

variables {
  region = "ap-southeast-7"
}

run "one_on_demand_server_by_default" {
  command = plan

  assert {
    condition     = length(aws_instance.server) == 1 && length(aws_instance.server[0].instance_market_options) == 0
    error_message = "The default is one On-Demand server."
  }
  assert {
    condition     = output.settings.hold_seconds == 300
    error_message = "A rate is held for five minutes by default."
  }
  assert {
    condition     = output.settings.unchanged_share == 0.8
    error_message = "The share of unchanged boards is that of the realistic workload."
  }
  assert {
    condition     = one(aws_dynamodb_table.benchmark.on_demand_throughput).max_read_request_units == 40000 && one(aws_dynamodb_table.benchmark.on_demand_throughput).max_write_request_units == 3000
    error_message = "The table must have a maximum throughput."
  }
  assert {
    condition     = length(aws_dynamodb_table.benchmark.warm_throughput) == 0
    error_message = "Warm throughput is charged, so it must be asked for."
  }
}

run "largest_count_on_spot" {
  command = plan

  variables {
    server_counts          = [1, 2, 4]
    server_purchase_option = "spot"
    table_warm_read_units  = 40000
  }

  assert {
    condition     = length(aws_instance.server) == 4 && alltrue([for server in aws_instance.server : one(server.instance_market_options).market_type == "spot"])
    error_message = "The largest count is created, all on Spot."
  }
  assert {
    condition     = length(aws_instance.load_generator.instance_market_options) == 0
    error_message = "The load generator stays On-Demand."
  }
  assert {
    condition     = one(aws_dynamodb_table.benchmark.warm_throughput).read_units_per_second == 40000 && one(aws_dynamodb_table.benchmark.warm_throughput).write_units_per_second == 4000
    error_message = "The table must be warmed as asked."
  }
}

run "profile_port_only_for_the_load_generator" {
  command = plan

  assert {
    condition     = one(aws_vpc_security_group_ingress_rule.profiles).from_port == 6060 && one(aws_vpc_security_group_ingress_rule.profiles).cidr_ipv4 == null && one(aws_vpc_security_group_ingress_rule.profiles).cidr_ipv6 == null
    error_message = "No address range may reach the profiles."
  }
}

run "no_profile_port_without_profiling" {
  command = plan

  variables {
    profile_seconds = 0
  }

  assert {
    condition     = length(aws_vpc_security_group_ingress_rule.profiles) == 0
    error_message = "Without profiling its port must stay closed."
  }
}

run "refuses_more_than_one_core" {
  command = plan

  variables {
    server_instance_type = "c7g.large"
  }

  expect_failures = [var.server_instance_type]
}

run "refuses_burstable_types_which_have_two_cores" {
  command = plan

  variables {
    server_instance_type = "t4g.medium"
  }

  expect_failures = [var.server_instance_type]
}

run "refuses_a_rate_for_several_counts" {
  command = plan

  variables {
    server_counts = [1, 2]
    request_rate  = 1000
  }

  expect_failures = [var.request_rate]
}
