# Plans against a substitute for the provider, so this needs no AWS access.
mock_provider "aws" {
  override_during = plan
  mock_data "aws_iam_policy_document" {
    defaults = { json = "{}" }
  }
  mock_data "aws_caller_identity" {
    defaults = { account_id = "111111111111" }
  }
  mock_data "aws_iam_policy" {
    defaults = { arn = "arn:aws:iam::111111111111:policy/SkipliRoleBoundary" }
  }
}
mock_provider "aws" {
  alias           = "dns"
  override_during = plan
}
mock_provider "archive" {}
mock_provider "random" {}

variables {
  environment       = "prod"
  region            = "ap-southeast-1"
  state_bucket      = "state"
  state_region      = "ap-southeast-1"
  ui_domain         = "skipli.schifferarchitecture.com"
  dns_role_arn      = "arn:aws:iam::111111111111:role/SkipliDnsProduction"
  dns_read_role_arn = "arn:aws:iam::111111111111:role/SkipliDnsRead"
  email_from_name   = "Skipli"
}

run "new_environment" {
  command = plan
  plan_options {
    target = [aws_lambda_function.skipli]
  }
  override_data {
    target = data.aws_cloudwatch_log_groups.api
    values = { log_group_names = ["/aws/lambda/SkipliAPIOther"] }
  }

  assert {
    condition     = aws_cloudwatch_log_group.api.retention_in_days == 30
    error_message = "The API's logs must be deleted after 30 days."
  }
  assert {
    condition     = aws_cloudwatch_log_group.api.name == "/aws/lambda/${aws_lambda_function.skipli.function_name}"
    error_message = "The group must be the one that the API's Lambda writes to."
  }
}

run "existing_group" {
  command = plan
  plan_options {
    target = [aws_cloudwatch_log_group.api]
  }
  override_data {
    target = data.aws_cloudwatch_log_groups.api
    values = { log_group_names = ["/aws/lambda/SkipliAPI", "/aws/lambda/SkipliAPIOther"] }
  }
  override_resource {
    target = aws_cloudwatch_log_group.api
    values = { tags_all = { Owner = "before" } }
  }

  assert {
    condition     = aws_cloudwatch_log_group.api.retention_in_days == 30
    error_message = "The logs of a group that exists must be deleted after 30 days."
  }
  assert {
    condition     = aws_cloudwatch_log_group.api.skip_destroy
    error_message = "The group and its logs must stay when it leaves the configuration."
  }
  assert {
    condition     = aws_cloudwatch_log_group.api.tags_all == tomap({ Owner = "before" })
    error_message = "A group that exists must be imported, not created again."
  }
}
