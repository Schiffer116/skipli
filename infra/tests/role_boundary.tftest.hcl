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

run "every_role_has_the_boundary" {
  command = plan
  plan_options {
    target = [aws_iam_role.lambda]
  }

  assert {
    condition     = aws_iam_role.lambda.permissions_boundary == "arn:aws:iam::111111111111:policy/SkipliRoleBoundary"
    error_message = "The API's role must have the boundary."
  }
  assert {
    condition = alltrue([
      for file in fileset(path.module, "*.tf") :
      length(regexall("resource \"aws_iam_role\" ", file(file))) == length(regexall("permissions_boundary += data.aws_iam_policy.role_boundary.arn", file(file)))
    ])
    error_message = "Every role in infra/ must have the boundary, or the deploy cannot create it."
  }
}
