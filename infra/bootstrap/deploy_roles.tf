# The roles that deploy.yaml signs in to. What each may do is in
# deploy_permissions.tf. ARNs are composed from names, so that a statement can
# name a resource which infra/ has not created yet, and so that tests see them.
locals {
  account_id = data.aws_caller_identity.current.account_id
  iam        = "arn:aws:iam::${local.account_id}"

  apply_role_name    = "GithubApplyRole"
  plan_role_name     = "GithubPlanRole"
  read_policy_name   = "SkipliDeployRead"
  role_boundary_name = "SkipliRoleBoundary"
  role_boundary_arn  = "${local.iam}:policy/${local.role_boundary_name}"

  apply_subject = "repo:${local.repo}:environment:${local.github_environment}"
  plan_subject  = "repo:${local.repo}:ref:refs/heads/${local.deploy_branch}"
}

data "aws_iam_policy_document" "github_trust" {
  for_each = { apply = local.apply_subject, plan = local.plan_subject }
  statement {
    actions = ["sts:AssumeRoleWithWebIdentity"]
    principals {
      type        = "Federated"
      identifiers = ["${local.iam}:oidc-provider/token.actions.githubusercontent.com"]
    }
    condition {
      test     = "StringEquals"
      variable = "token.actions.githubusercontent.com:aud"
      values   = ["sts.amazonaws.com"]
    }
    condition {
      test     = "StringEquals"
      variable = "token.actions.githubusercontent.com:sub"
      values   = [each.value]
    }
  }
}

resource "aws_iam_role" "apply" {
  name               = local.apply_role_name
  assume_role_policy = data.aws_iam_policy_document.github_trust["apply"].json
  depends_on         = [aws_iam_openid_connect_provider.github]
}

# A policy of its own, as a role's inline policies may have only 10,240 characters
# together.
resource "aws_iam_policy" "read" {
  name        = local.read_policy_name
  description = "What Terraform reads to compare infra/ with AWS."
  policy      = data.aws_iam_policy_document.read.json
}

resource "aws_iam_role_policy_attachment" "read" {
  for_each   = toset(concat([aws_iam_role.apply.name], aws_iam_role.plan[*].name))
  role       = each.value
  policy_arn = aws_iam_policy.read.arn
}

resource "aws_iam_role_policy" "apply" {
  for_each = {
    SkipliApply            = data.aws_iam_policy_document.apply.json
    SkipliProtectBootstrap = data.aws_iam_policy_document.protect_bootstrap.json
  }
  name   = each.key
  role   = aws_iam_role.apply.id
  policy = each.value
}

# Only Production is planned before somebody approves. Development plans and
# applies in one step.
resource "aws_iam_role" "plan" {
  count              = local.is_dev ? 0 : 1
  name               = local.plan_role_name
  assume_role_policy = data.aws_iam_policy_document.github_trust["plan"].json
  depends_on         = [aws_iam_openid_connect_provider.github]
}

resource "github_actions_variable" "apply_role_arn" {
  repository    = var.github_repository
  variable_name = "${local.variable_prefix}_APPLY_ROLE_ARN"
  value         = aws_iam_role.apply.arn
}

resource "github_actions_variable" "plan_role_arn" {
  count         = local.is_dev ? 0 : 1
  repository    = var.github_repository
  variable_name = "${local.variable_prefix}_PLAN_ROLE_ARN"
  value         = aws_iam_role.plan[0].arn
}
