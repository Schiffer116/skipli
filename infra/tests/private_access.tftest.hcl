# Plans against substitutes for the providers, so this needs no AWS access.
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
  mock_resource "aws_acm_certificate" {
    defaults = {
      arn                       = "arn:aws:acm:us-east-1:111111111111:certificate/a"
      domain_validation_options = []
    }
  }
  mock_resource "aws_cloudfront_function" {
    defaults = { arn = "arn:aws:cloudfront::111111111111:function/a" }
  }
  mock_resource "aws_sesv2_email_identity" {
    defaults = { arn = "arn:aws:ses:us-east-1:111111111111:identity/example.com" }
  }
}
mock_provider "aws" {
  alias           = "dns"
  override_during = plan
}
mock_provider "archive" {}
mock_provider "random" {
  override_during = plan
  mock_resource "random_password" {
    defaults = { result = "generated-secret" }
  }
}

# Production's settings, as in env/prod.tfvars.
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

run "public_without_link" {
  command = plan
  plan_options {
    target = [
      aws_cloudfront_distribution.skipli,
      aws_lambda_function.skipli,
    ]
  }

  assert {
    condition     = length(random_password.access_key) == 0 && length(regexall("private_link_version|public_access", file("env/prod.tfvars"))) == 0
    error_message = "Production must stay public, and the plan that its deploy uploads must hold no secret."
  }
  assert {
    condition     = length(random_password.access_key) + length(random_password.origin_secret) + length(aws_cloudfront_function.private_access) + length(aws_cloudfront_function.renew_access) == 0
    error_message = "A public environment must have no secret and no function for private access."
  }
  assert {
    condition     = aws_cloudfront_function.redirect_to_index.code == <<-EOF
      function handler(event) {
        var req = event.request;
        if (req.uri.indexOf('.') === -1) req.uri = '/index.html';
        return req;
      }
    EOF
    error_message = "The code of RedirectToIndex must not change."
  }
  assert {
    condition     = aws_cloudfront_function.realtime_path.code == <<-EOF
      function handler(event) {
        var req = event.request;
        req.uri = '/ws';
        return req;
      }
    EOF
    error_message = "The code of RealtimePath must not change."
  }
  assert {
    condition     = !contains(keys(aws_lambda_function.skipli.environment[0].variables), "ORIGIN_SECRET")
    error_message = "The Lambda must get no new variable."
  }
  assert {
    condition     = alltrue([for origin in aws_cloudfront_distribution.skipli.origin : length(origin.custom_header) == 0])
    error_message = "CloudFront must add no header."
  }
  assert {
    condition     = length(aws_cloudfront_distribution.skipli.default_cache_behavior[0].function_association) == 1 && length(aws_cloudfront_distribution.skipli.ordered_cache_behavior[1].function_association) == 0 && aws_cloudfront_distribution.skipli.default_cache_behavior[0].viewer_protocol_policy == "allow-all"
    error_message = "What CloudFront does with a request must not change."
  }
}

run "public_with_link" {
  command = plan
  plan_options {
    target = [
      aws_cloudfront_distribution.skipli,
      aws_lambda_function.skipli,
    ]
  }
  variables {
    private_link_version = 1
  }

  assert {
    condition     = !strcontains(join("", [aws_cloudfront_function.redirect_to_index.code, aws_cloudfront_function.realtime_path.code]), "503") && !contains(keys(aws_lambda_function.skipli.environment[0].variables), "ORIGIN_SECRET")
    error_message = "A link alone must refuse nobody."
  }
  assert {
    condition     = length([for origin in aws_cloudfront_distribution.skipli.origin : origin if length(origin.custom_header) == 1]) == 2
    error_message = "CloudFront must send the secret header to both Gateways, and not to S3."
  }
}

run "private" {
  command = plan
  plan_options {
    target = [
      aws_cloudfront_distribution.skipli,
      aws_lambda_function.skipli,
    ]
  }
  variables {
    private_link_version = 1
    public_access        = false
  }

  assert {
    condition     = alltrue([for function in [aws_cloudfront_function.redirect_to_index, aws_cloudfront_function.realtime_path, aws_cloudfront_function.private_access[0]] : strcontains(function.code, "(req.cookies || {})['__Host-private-access'];\nif (!key")])
    error_message = "Every viewer request function must check the cookie."
  }
  assert {
    condition     = !strcontains(join("", [aws_cloudfront_function.private_access[0].code, aws_cloudfront_function.renew_access[0].code, aws_cloudfront_function.redirect_to_index.code, aws_cloudfront_function.realtime_path.code]), nonsensitive(random_password.access_key[0].result))
    error_message = "Plans print the functions' code, so it must not hold the key."
  }
  assert {
    condition     = nonsensitive(aws_lambda_function.skipli.environment[0].variables["ORIGIN_SECRET"] == random_password.origin_secret[0].result)
    error_message = "The Lambda must know the header's secret."
  }
}

run "private_without_link_is_refused" {
  command = plan
  plan_options {
    target = [aws_lambda_function.skipli]
  }
  variables {
    public_access = false
  }
  expect_failures = [var.public_access]
}
