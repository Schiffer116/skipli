provider "aws" {
  region = var.state_region
  default_tags {
    tags = {
      Project     = "Skipli"
      Environment = var.environment
      ManagedBy   = "terraform"
    }
  }
}

provider "github" {
  token = var.github_token
  owner = var.github_owner
}

locals {
  is_dev             = var.environment == "dev"
  github_environment = local.is_dev ? "development" : "production"
  deploy_branch      = local.is_dev ? "dev" : "master"
  variable_prefix    = upper(var.environment)
  repo               = "${var.github_owner}/${var.github_repository}"
  shared_dns_count   = local.is_dev && var.shared_dns_role_retained ? 1 : 0
  oidc_subjects = local.is_dev ? [
    "repo:${local.repo}:environment:development",
    ] : [
    "repo:${local.repo}:ref:refs/heads/master",
    "repo:${local.repo}:environment:production",
  ]
}

data "aws_caller_identity" "current" {}

resource "aws_s3_bucket" "state" {
  bucket           = local.state_bucket_name
  bucket_namespace = "account-regional"
  lifecycle {
    prevent_destroy = true
  }
}

resource "aws_s3_bucket_versioning" "state" {
  bucket = aws_s3_bucket.state.id
  versioning_configuration {
    status = "Enabled"
  }
}

# CloudFront serves the UI from the ui/ prefix of this bucket. The policy is here
# and not in infra/, because whoever may change it can open the state to others.
# It allows any distribution of this account, as infra/ creates the distribution
# later, and with a generated id.
data "aws_iam_policy_document" "state_bucket" {
  statement {
    sid       = "AllowCloudFrontRead"
    actions   = ["s3:GetObject"]
    resources = ["${local.state_bucket_arn}/ui/*"]
    principals {
      type        = "Service"
      identifiers = ["cloudfront.amazonaws.com"]
    }
    condition {
      test     = "ArnLike"
      variable = "AWS:SourceArn"
      values   = [local.distribution_arns]
    }
  }
}

# infra/ created the policy in both accounts. Remove this, and its variable, once
# both have applied it.
import {
  for_each = var.state_bucket_policy_exists ? toset([local.state_bucket_name]) : toset([])
  to       = aws_s3_bucket_policy.state
  id       = each.value
}

resource "aws_s3_bucket_policy" "state" {
  bucket = aws_s3_bucket.state.id
  policy = data.aws_iam_policy_document.state_bucket.json
}

resource "aws_iam_openid_connect_provider" "github" {
  url            = "https://token.actions.githubusercontent.com"
  client_id_list = ["sts.amazonaws.com"]
}

# The administrator that deployed before deploy_roles.tf. It stays until the new
# roles have made a deploy, so that reverting deploy.yaml is enough to go back.
data "aws_iam_policy_document" "deploy_trust" {
  count = var.administrator_role_retained ? 1 : 0
  statement {
    actions = ["sts:AssumeRoleWithWebIdentity"]
    principals {
      type        = "Federated"
      identifiers = [aws_iam_openid_connect_provider.github.arn]
    }
    condition {
      test     = "StringEquals"
      variable = "token.actions.githubusercontent.com:aud"
      values   = ["sts.amazonaws.com"]
    }
    condition {
      test     = "StringEquals"
      variable = "token.actions.githubusercontent.com:sub"
      values   = local.oidc_subjects
    }
  }
}

resource "aws_iam_role" "deploy" {
  count              = var.administrator_role_retained ? 1 : 0
  name               = "GithubDeployRole"
  assume_role_policy = data.aws_iam_policy_document.deploy_trust[0].json
}

resource "aws_iam_role_policy_attachment" "deploy_admin" {
  count      = var.administrator_role_retained ? 1 : 0
  role       = aws_iam_role.deploy[0].name
  policy_arn = "arn:aws:iam::aws:policy/AdministratorAccess"
}

data "github_user" "reviewer" {
  username = var.github_owner
}

resource "github_repository_environment" "deploy" {
  repository          = var.github_repository
  environment         = local.github_environment
  prevent_self_review = false

  dynamic "reviewers" {
    for_each = local.is_dev ? [] : [1]
    content {
      users = [data.github_user.reviewer.id]
    }
  }

  deployment_branch_policy {
    protected_branches     = false
    custom_branch_policies = true
  }
}

resource "github_repository_environment_deployment_policy" "deploy" {
  repository     = var.github_repository
  environment    = github_repository_environment.deploy.environment
  branch_pattern = local.deploy_branch
}

resource "github_actions_variable" "deploy_role_arn" {
  count         = var.administrator_role_retained ? 1 : 0
  repository    = var.github_repository
  variable_name = "${local.variable_prefix}_DEPLOY_ROLE_ARN"
  value         = aws_iam_role.deploy[0].arn
}

resource "github_actions_variable" "aws_region" {
  repository    = var.github_repository
  variable_name = "${local.variable_prefix}_AWS_REGION"
  value         = var.state_region
}

resource "github_actions_variable" "ui_bucket" {
  repository    = var.github_repository
  variable_name = "${local.variable_prefix}_UI_BUCKET"
  value         = aws_s3_bucket.state.bucket
}

data "aws_route53_zone" "zone" {
  count = local.is_dev ? 1 : 0
  name  = var.hosted_zone
}

# The DNS role of both environments before dns_roles.tf. Only the old deploy roles,
# and administrators who apply an older infra/, still use it. It stays until both
# deploy roles are gone.
data "aws_iam_policy_document" "dns_trust" {
  count = local.shared_dns_count
  statement {
    actions = ["sts:AssumeRole"]
    principals {
      type        = "AWS"
      identifiers = [data.aws_caller_identity.current.account_id, var.production_account_id]
    }
    condition {
      test     = "ArnEquals"
      variable = "aws:PrincipalArn"
      values = concat(
        ["${local.development_iam}:role/GithubDeployRole", "${local.production_iam}:role/GithubDeployRole"],
        var.local_administrator_arns,
        var.production_administrator_arns,
      )
    }
  }
}

data "aws_iam_policy_document" "dns" {
  count = local.shared_dns_count
  statement {
    actions = [
      "route53:ChangeResourceRecordSets",
      "route53:ListResourceRecordSets",
      "route53:GetHostedZone",
      "route53:ListTagsForResource",
    ]
    resources = [data.aws_route53_zone.zone[0].arn]
  }
  statement {
    actions   = ["route53:GetChange"]
    resources = ["arn:aws:route53:::change/*"]
  }
  statement {
    actions   = ["route53:ListHostedZones", "route53:ListHostedZonesByName"]
    resources = ["*"]
  }
}

resource "aws_iam_role" "dns" {
  count              = local.shared_dns_count
  name               = "SkipliDns"
  assume_role_policy = data.aws_iam_policy_document.dns_trust[0].json
}

resource "aws_iam_role_policy" "dns" {
  count  = local.shared_dns_count
  name   = "SkipliDnsRecords"
  role   = aws_iam_role.dns[0].id
  policy = data.aws_iam_policy_document.dns[0].json
}

resource "aws_route53_record" "dmarc" {
  count   = local.is_dev ? 1 : 0
  zone_id = data.aws_route53_zone.zone[0].zone_id
  name    = "_dmarc.${var.hosted_zone}"
  type    = "TXT"
  ttl     = 600
  records = ["v=DMARC1; p=none;"]
}

resource "github_repository_ruleset" "master" {
  count       = local.is_dev ? 1 : 0
  name        = "master"
  repository  = var.github_repository
  target      = "branch"
  enforcement = "active"

  conditions {
    ref_name {
      include = ["refs/heads/master"]
      exclude = []
    }
  }

  rules {
    deletion         = true
    non_fast_forward = true

    pull_request {
      required_approving_review_count = 0
    }

    required_status_checks {
      required_check {
        context = "ui"
      }
      required_check {
        context = "api"
      }
      required_check {
        context = "infra"
      }
      required_check {
        context = "pr-source"
      }
    }
  }
}
