# Plans with the real AWS provider, which renders the policies, but with
# substitutes for everything it would ask AWS. So this needs no AWS access.
provider "aws" {
  region                      = "ap-southeast-1"
  access_key                  = "none"
  secret_key                  = "none"
  skip_credentials_validation = true
  skip_metadata_api_check     = true
  skip_requesting_account_id  = true
}
mock_provider "github" {
  override_during = plan
  mock_data "github_user" {
    defaults = { id = "1" }
  }
}

override_data {
  target          = data.aws_caller_identity.current
  override_during = plan
  values          = { account_id = "111111111111" }
}
override_data {
  target          = data.aws_route53_zone.zone
  override_during = plan
  values          = { arn = "arn:aws:route53:::hostedzone/Z", zone_id = "Z" }
}

variables {
  state_region           = "ap-southeast-1"
  github_token           = "none"
  production_account_id  = "222222222222"
  development_account_id = "333333333333"
  # An import would ask AWS.
  state_bucket_policy_exists = false
}

run "production" {
  command = plan
  variables {
    environment = "prod"
  }

  assert {
    condition = alltrue([
      for name, subject in { apply = "environment:production", plan = "ref:refs/heads/master" } :
      jsondecode(data.aws_iam_policy_document.github_trust[name].json).Statement[*].Condition.StringEquals["token.actions.githubusercontent.com:sub"] == ["repo:Schiffer116/skipli:${subject}"]
    ])
    error_message = "Only the approved job may apply, and only master may plan."
  }
  assert {
    condition = (
      jsondecode(aws_iam_role.apply.assume_role_policy) == jsondecode(data.aws_iam_policy_document.github_trust["apply"].json) &&
      jsondecode(aws_iam_role.plan[0].assume_role_policy) == jsondecode(data.aws_iam_policy_document.github_trust["plan"].json)
    )
    error_message = "Each role must have its own trust policy."
  }
  assert {
    condition     = toset(keys(aws_iam_role_policy_attachment.read)) == toset(["GithubApplyRole", "GithubPlanRole"]) && jsondecode(aws_iam_policy.read.policy) == jsondecode(data.aws_iam_policy_document.read.json)
    error_message = "The plan role must have the reading rights and no others."
  }
  assert {
    condition = alltrue([
      for action in flatten(jsondecode(data.aws_iam_policy_document.read.json).Statement[*].Action) :
      can(regex("^([a-z0-9-]+:(Get|List|Describe)[A-Za-z]*|apigateway:GET|sts:AssumeRole)$", action))
    ])
    error_message = "The plan role must not be able to write anything."
  }
  assert {
    condition     = [for s in jsondecode(data.aws_iam_policy_document.read.json).Statement : s.Resource if contains(flatten([s.Action]), "sts:AssumeRole")] == ["arn:aws:iam::333333333333:role/SkipliDnsRead"]
    error_message = "The plan role must not get a role that writes records."
  }
  assert {
    condition     = [for s in jsondecode(data.aws_iam_policy_document.read.json).Statement : s.Resource if contains(flatten([s.Action]), "s3:GetObject")] == ["arn:aws:s3:::skipli-111111111111-ap-southeast-1-an/infra/terraform.tfstate"]
    error_message = "The plan role must read the state of infra/ and no other object."
  }
  assert {
    condition     = length([for s in jsondecode(data.aws_iam_policy_document.apply.json).Statement : s if strcontains(lower(s.Sid), "e2e")]) == 0
    error_message = "Production has no E2E mail."
  }
  assert {
    condition     = [for s in jsondecode(data.aws_iam_policy_document.apply.json).Statement : s.Resource if s.Sid == "DeleteRetiredFunctions"] == ["arn:aws:lambda:ap-southeast-1:111111111111:function:SkipliRealtime"]
    error_message = "The next release must be able to delete SkipliRealtime."
  }
  assert {
    condition     = length(aws_iam_role.environment_dns) == 0 && length(aws_iam_role.deploy) == 1
    error_message = "Production must have no DNS role, and keep the old deploy role until the new ones have made a deploy."
  }
}

run "development" {
  command = plan
  variables {
    environment                   = "dev"
    development_domain_key_tokens = ["devtoken"]
    production_domain_key_tokens  = ["prodtoken"]
    local_administrator_arns      = ["arn:aws:iam::111111111111:user/administrator"]
    production_administrator_arns = ["arn:aws:iam::222222222222:user/administrator"]
  }

  # Exactly these, so that nobody is left out and nobody else gets in.
  assert {
    condition = {
      for name, role in merge(aws_iam_role.environment_dns, { SkipliDns = aws_iam_role.dns[0] }) :
      name => toset(flatten([jsondecode(role.assume_role_policy).Statement[0].Condition.ArnEquals["aws:PrincipalArn"]]))
      } == {
      SkipliDns = toset([
        "arn:aws:iam::111111111111:role/GithubDeployRole",
        "arn:aws:iam::222222222222:role/GithubDeployRole",
        "arn:aws:iam::111111111111:user/administrator",
        "arn:aws:iam::222222222222:user/administrator",
      ])
      SkipliDnsRead = toset([
        "arn:aws:iam::111111111111:role/GithubApplyRole",
        "arn:aws:iam::222222222222:role/GithubApplyRole",
        "arn:aws:iam::222222222222:role/GithubPlanRole",
        "arn:aws:iam::111111111111:user/administrator",
        "arn:aws:iam::222222222222:user/administrator",
      ])
      SkipliDnsDevelopment = toset([
        "arn:aws:iam::111111111111:role/GithubApplyRole",
        "arn:aws:iam::111111111111:user/administrator",
      ])
      SkipliDnsProduction = toset([
        "arn:aws:iam::222222222222:role/GithubApplyRole",
        "arn:aws:iam::222222222222:user/administrator",
      ])
    }
    error_message = "Each DNS role must admit its deploy roles and its own environment's administrator, and nobody else."
  }

  assert {
    condition     = jsondecode(aws_iam_role.apply.assume_role_policy).Statement[*].Condition.StringEquals["token.actions.githubusercontent.com:sub"] == ["repo:Schiffer116/skipli:environment:development"] && length(aws_iam_role.plan) == 0
    error_message = "Development must have one role, for jobs of its environment."
  }

  # Every policy that lets somebody do something.
  assert {
    condition = alltrue(flatten([
      for document in [data.aws_iam_policy_document.read, data.aws_iam_policy_document.apply, data.aws_iam_policy_document.role_boundary] : [
        for s in jsondecode(document.json).Statement : [
          for action in flatten([s.Action]) : !can(regex("^(\\*|[a-z0-9-]+:\\*)$", action)) && !startswith(action, "organizations:")
        ] if s.Effect == "Allow"
      ]
    ]))
    error_message = "No statement may allow every action, or every action of a service."
  }
  assert {
    condition     = length(flatten([for s in jsondecode(data.aws_iam_policy_document.role_boundary.json).Statement : [for action in flatten([s.Action]) : action if can(regex("^(iam|sts|s3|organizations|lambda):", action))]])) == 0
    error_message = "A role created by infra/ must reach no roles, no state and no code."
  }
  assert {
    condition = alltrue(flatten([
      for s in jsondecode(data.aws_iam_policy_document.apply.json).Statement : [
        for action in flatten([s.Action]) :
        try(s.Condition.ArnEquals["iam:PermissionsBoundary"], "") == "arn:aws:iam::111111111111:policy/SkipliRoleBoundary"
        if startswith(action, "iam:") && !contains(["iam:TagRole", "iam:UntagRole", "iam:PassRole", "iam:CreateServiceLinkedRole"], action)
      ]
    ]))
    error_message = "Roles may be created and changed only with the boundary."
  }
  assert {
    condition = alltrue(flatten([
      for s in jsondecode(data.aws_iam_policy_document.apply.json).Statement : [
        for resource in flatten([s.Resource]) :
        resource == "arn:aws:iam::111111111111:role/SkipliLambdaExecutionRole" || (s.Sid == "ServiceLinkedRoles" && startswith(resource, "arn:aws:iam::111111111111:role/aws-service-role/"))
      ] if anytrue([for action in flatten([s.Action]) : startswith(action, "iam:")])
    ]))
    error_message = "The deploy may change only the roles that infra/ creates, by name."
  }
  assert {
    condition = alltrue([
      for s in jsondecode(data.aws_iam_policy_document.apply.json).Statement :
      try(s.Condition.StringEquals["iam:PassedToService"], "") == "lambda.amazonaws.com"
      if contains(flatten([s.Action]), "iam:PassRole")
    ])
    error_message = "A role may be passed to Lambda only."
  }
  assert {
    condition = length([
      for action in flatten(jsondecode(data.aws_iam_policy_document.apply.json).Statement[*].Action) : action
      if contains(["dynamodb:DeleteTable", "cognito-idp:DeleteUserPool", "s3:DeleteBucketPolicy", "s3:PutBucketPolicy"], action) && length([
        for s in jsondecode(data.aws_iam_policy_document.apply.json).Statement : s
        if contains(flatten([s.Action]), action) && s.Resource != "arn:aws:s3:::skipli-e2e-mail-111111111111"
      ]) > 0
    ]) == 0
    error_message = "A deploy must not delete the table or the user pool, nor change who reads the state bucket."
  }
  # AWS counts a role's inline policies together.
  assert {
    condition     = sum([for policy in aws_iam_role_policy.apply : length(jsonencode(jsondecode(policy.policy)))]) <= 10240 && length(jsonencode(jsondecode(data.aws_iam_policy_document.read.json))) <= 6144
    error_message = "A role's inline policies may have 10,240 characters, and a policy of its own 6,144."
  }

  assert {
    condition     = jsondecode(aws_iam_role_policy.dns_write["SkipliDnsDevelopment"].policy).Statement[0].Condition["ForAllValues:StringLike"]["route53:ChangeResourceRecordSetsNormalizedRecordNames"] == ["dev.skipli.schifferarchitecture.com", "*.dev.skipli.schifferarchitecture.com", "devtoken._domainkey.schifferarchitecture.com"]
    error_message = "Development must write its own records only."
  }
  assert {
    condition     = jsondecode(aws_iam_role_policy.dns_write["SkipliDnsProduction"].policy).Statement[0].Condition["ForAllValues:StringLike"]["route53:ChangeResourceRecordSetsNormalizedRecordNames"] == ["skipli.schifferarchitecture.com", "_*.skipli.schifferarchitecture.com", "prodtoken._domainkey.schifferarchitecture.com"]
    error_message = "Production must write its own records only."
  }
  assert {
    condition     = jsondecode(aws_iam_role_policy.dns_write["SkipliDnsProduction"].policy).Statement[0].Condition["ForAllValues:StringNotLike"]["route53:ChangeResourceRecordSetsNormalizedRecordNames"] == "*.dev.skipli.schifferarchitecture.com"
    error_message = "Production must not write Development's records."
  }
  assert {
    condition     = !contains(keys(aws_iam_role_policy.dns_write), "SkipliDnsRead")
    error_message = "The role for plans must only read."
  }
  assert {
    condition = alltrue([
      for role in concat(values(aws_iam_role.environment_dns), aws_iam_role.dns) :
      length(jsondecode(role.assume_role_policy).Statement) == 1 && length(jsondecode(role.assume_role_policy).Statement[0].Condition.ArnEquals["aws:PrincipalArn"]) > 0
    ])
    error_message = "A DNS role must name who may use it, not whole accounts."
  }
}

run "after_the_switch" {
  command = plan
  variables {
    environment                 = "dev"
    administrator_role_retained = false
    shared_dns_role_retained    = false

    production_administrator_arns = ["arn:aws:iam::222222222222:role/administrator"]
  }

  assert {
    condition     = length(aws_iam_role.deploy) + length(aws_iam_role_policy_attachment.deploy_admin) + length(github_actions_variable.deploy_role_arn) + length(aws_iam_role.dns) == 0
    error_message = "Nothing of the administrator role may be left."
  }
}

run "development_requires_an_administrator_of_production" {
  command = plan
  variables {
    environment = "dev"
  }
  expect_failures = [var.production_administrator_arns]
}

run "a_whole_account_is_no_administrator" {
  command = plan
  variables {
    environment                   = "dev"
    production_administrator_arns = ["arn:aws:iam::222222222222:root"]
  }
  expect_failures = [var.production_administrator_arns]
}

run "a_wildcard_is_no_administrator" {
  command = plan
  variables {
    environment                   = "dev"
    production_administrator_arns = ["arn:aws:iam::222222222222:user/*"]
  }
  expect_failures = [var.production_administrator_arns]
}

run "an_administrator_of_production_is_in_its_account" {
  command = plan
  variables {
    environment                   = "dev"
    production_administrator_arns = ["arn:aws:iam::111111111111:user/administrator"]
  }
  expect_failures = [var.production_administrator_arns]
}
