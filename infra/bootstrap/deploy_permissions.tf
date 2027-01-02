# What the deploy may do: only what infra/ contains and deploy.yaml does. A new
# kind of resource in infra/ needs its rights here first (README, "Give the
# deploy a new right").
locals {
  state_bucket_name = "skipli-${local.account_id}-${var.state_region}-an"
  state_bucket_arn  = "arn:aws:s3:::${local.state_bucket_name}"
  state_object_arn  = "${local.state_bucket_arn}/infra/terraform.tfstate"

  table_arn          = "arn:aws:dynamodb:${var.state_region}:${local.account_id}:table/Skipli"
  lambda_arn         = "arn:aws:lambda:${var.state_region}:${local.account_id}:function"
  logs_arn           = "arn:aws:logs:${var.state_region}:${local.account_id}:log-group:/aws/lambda"
  function_arn       = "${local.lambda_arn}:SkipliAPI"
  log_group_arn      = "${local.logs_arn}/SkipliAPI"
  email_identity_arn = "arn:aws:ses:us-east-1:${local.account_id}:identity/${var.hosted_zone}"
  e2e_bucket_arn     = "arn:aws:s3:::skipli-e2e-mail-${local.account_id}"

  # Production still runs this second function, and its next release deletes it.
  # Until then it must be readable and keep working. Empty the list afterwards.
  retired_functions = local.is_dev ? [] : ["SkipliRealtime"]

  # Every role that infra/ may create. Each must have the boundary.
  managed_role_arns = ["${local.iam}:role/SkipliLambdaExecutionRole"]

  edge_function_arns = [
    for name in ["PrivateAccess", "RealtimePath", "RedirectToIndex", "RenewAccess"] :
    "arn:aws:cloudfront::${local.account_id}:function/${name}"
  ]

  # Their ids are generated. Changes are limited by the tag Project instead.
  user_pool_arns    = "arn:aws:cognito-idp:us-east-1:${local.account_id}:userpool/*"
  certificate_arns  = "arn:aws:acm:us-east-1:${local.account_id}:certificate/*"
  distribution_arns = "arn:aws:cloudfront::${local.account_id}:distribution/*"

  # Neither a name nor a tag limits these: origin access controls have no tags,
  # and the ARN of a Gateway API holds only its generated id.
  origin_access_control_arns = "arn:aws:cloudfront::${local.account_id}:origin-access-control/*"
  gateway_arns = [
    "arn:aws:apigateway:${var.state_region}::/apis",
    "arn:aws:apigateway:${var.state_region}::/apis/*",
    "arn:aws:apigateway:${var.state_region}::/tags/*",
  ]

  dns_read_role_arn  = "arn:aws:iam::${local.development_account_id}:role/SkipliDnsRead"
  dns_write_role_arn = "arn:aws:iam::${local.development_account_id}:role/${local.is_dev ? "SkipliDnsDevelopment" : "SkipliDnsProduction"}"
}

# What Terraform reads to compare infra/ with AWS. Settings only: no items of the
# table, no objects but the state, no logs. This is all the plan role has.
data "aws_iam_policy_document" "read" {
  statement {
    sid       = "State"
    actions   = ["s3:GetObject"]
    resources = [local.state_object_arn]
  }

  # Names of all keys, also of bootstrap's state, but not what is in them.
  statement {
    sid = "StateBucket"
    actions = [
      "s3:GetBucketLocation",
      "s3:GetBucketPolicy",
      "s3:GetBucketWebsite",
      "s3:ListBucket",
    ]
    resources = [local.state_bucket_arn]
  }

  statement {
    sid       = "ZoneRole"
    actions   = ["sts:AssumeRole"]
    resources = [local.dns_read_role_arn]
  }

  statement {
    sid = "Roles"
    actions = [
      "iam:GetRole",
      "iam:GetRolePolicy",
      "iam:ListAttachedRolePolicies",
      "iam:ListInstanceProfilesForRole",
      "iam:ListRolePolicies",
    ]
    resources = local.managed_role_arns
  }

  statement {
    sid       = "RoleBoundary"
    actions   = ["iam:GetPolicy", "iam:GetPolicyVersion"]
    resources = [local.role_boundary_arn]
  }

  statement {
    sid = "Function"
    actions = [
      "lambda:GetFunction",
      "lambda:GetFunctionCodeSigningConfig",
      "lambda:GetFunctionConfiguration",
      "lambda:GetPolicy",
      "lambda:ListTags",
      "lambda:ListVersionsByFunction",
    ]
    resources = concat(
      [local.function_arn, "${local.function_arn}:*"],
      [for name in local.retired_functions : "${local.lambda_arn}:${name}"],
    )
  }

  statement {
    sid = "Table"
    actions = [
      "dynamodb:DescribeContinuousBackups",
      "dynamodb:DescribeTable",
      "dynamodb:DescribeTimeToLive",
      "dynamodb:ListTagsOfResource",
    ]
    resources = [local.table_arn]
  }

  statement {
    sid       = "LogGroup"
    actions   = ["logs:ListTagsForResource"]
    resources = [local.log_group_arn, "${local.log_group_arn}:*"]
  }

  statement {
    sid       = "Gateway"
    actions   = ["apigateway:GET"]
    resources = local.gateway_arns
  }

  statement {
    sid = "Edge"
    actions = [
      "cloudfront:DescribeFunction",
      "cloudfront:GetDistribution",
      "cloudfront:GetFunction",
      "cloudfront:GetOriginAccessControl",
      "cloudfront:ListTagsForResource",
    ]
    resources = concat([local.distribution_arns, local.origin_access_control_arns], local.edge_function_arns)
  }

  statement {
    sid = "Accounts"
    actions = [
      "cognito-idp:DescribeUserPool",
      "cognito-idp:DescribeUserPoolClient",
      "cognito-idp:GetUserPoolMfaConfig",
      "cognito-idp:ListTagsForResource",
    ]
    resources = [local.user_pool_arns]
  }

  statement {
    sid       = "Certificate"
    actions   = ["acm:DescribeCertificate", "acm:ListTagsForCertificate"]
    resources = [local.certificate_arns]
  }

  statement {
    sid       = "EmailIdentity"
    actions   = ["ses:GetEmailIdentity", "ses:ListTagsForResource"]
    resources = [local.email_identity_arn]
  }

  # AWS lets no resource be named for listing log groups.
  statement {
    sid       = "ListLogGroups"
    actions   = ["logs:DescribeLogGroups"]
    resources = ["*"]
  }

  dynamic "statement" {
    for_each = local.is_dev ? [1] : []
    content {
      sid = "E2eMailBucket"
      actions = [
        "s3:GetAccelerateConfiguration",
        "s3:GetBucket*", # settings, each with its own action
        "s3:GetEncryptionConfiguration",
        "s3:GetLifecycleConfiguration",
        "s3:GetReplicationConfiguration",
        "s3:ListBucket",
        "s3:ListTagsForResource",
      ]
      resources = [local.e2e_bucket_arn]
    }
  }

  # AWS lets no resource be named for receipt rules.
  dynamic "statement" {
    for_each = local.is_dev ? [1] : []
    content {
      sid = "E2eReceiptRules"
      actions = [
        "ses:DescribeActiveReceiptRuleSet",
        "ses:DescribeReceiptRule",
        "ses:DescribeReceiptRuleSet",
      ]
      resources = ["*"]
    }
  }
}

# There is deliberately no right to delete the table or the user pool: a deploy
# must not be able to delete what people wrote, or their accounts.
data "aws_iam_policy_document" "apply" {
  # The lock is the only object beside ui/ that may be deleted.
  statement {
    sid       = "WriteState"
    actions   = ["s3:PutObject"]
    resources = [local.state_object_arn]
  }

  statement {
    sid       = "StateLock"
    actions   = ["s3:GetObject", "s3:PutObject", "s3:DeleteObject"]
    resources = ["${local.state_object_arn}.tflock"]
  }

  statement {
    sid       = "UploadUi"
    actions   = ["s3:PutObject", "s3:DeleteObject"]
    resources = ["${local.state_bucket_arn}/ui/*"]
  }

  statement {
    sid       = "RecordsRole"
    actions   = ["sts:AssumeRole"]
    resources = [local.dns_write_role_arn]
  }

  # On PutRolePermissionsBoundary and CreateRole the condition is about the
  # boundary in the request, on the others about the one the role has.
  statement {
    sid = "ManageBoundedRoles"
    actions = [
      "iam:CreateRole",
      "iam:DeleteRole",
      "iam:DeleteRolePolicy",
      "iam:PutRolePermissionsBoundary",
      "iam:PutRolePolicy",
      "iam:UpdateAssumeRolePolicy",
      "iam:UpdateRole",
    ]
    resources = local.managed_role_arns
    condition {
      test     = "ArnEquals"
      variable = "iam:PermissionsBoundary"
      values   = [local.role_boundary_arn]
    }
  }

  statement {
    sid       = "AttachLogPolicy"
    actions   = ["iam:AttachRolePolicy", "iam:DetachRolePolicy"]
    resources = local.managed_role_arns
    condition {
      test     = "ArnEquals"
      variable = "iam:PermissionsBoundary"
      values   = [local.role_boundary_arn]
    }
    condition {
      test     = "ArnEquals"
      variable = "iam:PolicyARN"
      values   = ["arn:aws:iam::aws:policy/service-role/AWSLambdaBasicExecutionRole"]
    }
  }

  # AWS has no condition on the boundary for these. Tags decide nothing here.
  statement {
    sid       = "TagRoles"
    actions   = ["iam:TagRole", "iam:UntagRole"]
    resources = local.managed_role_arns
  }

  # Nor for PassRole, so the roles are named and the service is fixed.
  statement {
    sid       = "PassRoleToLambda"
    actions   = ["iam:PassRole"]
    resources = local.managed_role_arns
    condition {
      test     = "StringEquals"
      variable = "iam:PassedToService"
      values   = ["lambda.amazonaws.com"]
    }
  }

  # AWS creates these roles itself, with policies nobody can change, when the
  # first user pool sends through SES and the first Gateway API is created.
  statement {
    sid     = "ServiceLinkedRoles"
    actions = ["iam:CreateServiceLinkedRole"]
    resources = [
      "${local.iam}:role/aws-service-role/email.cognito-idp.amazonaws.com/*",
      "${local.iam}:role/aws-service-role/ops.apigateway.amazonaws.com/*",
    ]
  }

  statement {
    sid = "ManageFunction"
    actions = [
      "lambda:CreateFunction",
      "lambda:DeleteFunction",
      "lambda:DeleteFunctionConcurrency",
      "lambda:PutFunctionConcurrency",
      "lambda:TagResource",
      "lambda:UntagResource",
      "lambda:UpdateFunctionCode",
      "lambda:UpdateFunctionConfiguration",
    ]
    resources = [local.function_arn]
  }

  dynamic "statement" {
    for_each = length(local.retired_functions) > 0 ? [1] : []
    content {
      sid       = "DeleteRetiredFunctions"
      actions   = ["lambda:DeleteFunction", "lambda:RemovePermission"]
      resources = [for name in local.retired_functions : "${local.lambda_arn}:${name}"]
    }
  }

  # Only API Gateway may be allowed to call the function.
  statement {
    sid       = "ManageFunctionCallers"
    actions   = ["lambda:AddPermission", "lambda:RemovePermission"]
    resources = [local.function_arn]
    condition {
      test     = "StringEquals"
      variable = "lambda:Principal"
      values   = ["apigateway.amazonaws.com"]
    }
  }

  statement {
    sid = "ManageTable"
    actions = [
      "dynamodb:CreateTable",
      "dynamodb:TagResource",
      "dynamodb:UntagResource",
      "dynamodb:UpdateContinuousBackups",
      "dynamodb:UpdateTable",
      "dynamodb:UpdateTimeToLive",
    ]
    resources = [local.table_arn]
  }

  statement {
    sid = "ManageLogGroup"
    actions = [
      "logs:CreateLogGroup",
      "logs:DeleteRetentionPolicy",
      "logs:PutRetentionPolicy",
      "logs:TagResource",
      "logs:UntagResource",
    ]
    resources = [local.log_group_arn, "${local.log_group_arn}:*"]
  }

  # See gateway_arns: this covers every HTTP and WebSocket API of the region.
  statement {
    sid       = "ManageGateway"
    actions   = ["apigateway:DELETE", "apigateway:PATCH", "apigateway:POST", "apigateway:PUT"]
    resources = local.gateway_arns
  }

  statement {
    sid = "ManageEdgeFunctions"
    actions = [
      "cloudfront:DeleteFunction",
      "cloudfront:PublishFunction",
      "cloudfront:TagResource",
      "cloudfront:UntagResource",
      "cloudfront:UpdateFunction",
    ]
    resources = local.edge_function_arns
  }

  statement {
    sid       = "ManageOriginAccessControls"
    actions   = ["cloudfront:DeleteOriginAccessControl", "cloudfront:UpdateOriginAccessControl"]
    resources = [local.origin_access_control_arns]
  }

  # AWS lets neither a resource nor a tag be named for this one.
  statement {
    sid       = "CreateOriginAccessControl"
    actions   = ["cloudfront:CreateOriginAccessControl"]
    resources = ["*"]
  }

  # Changes only what already has the tag.
  statement {
    sid = "ManageTaggedResources"
    actions = [
      "acm:DeleteCertificate",
      "acm:RemoveTagsFromCertificate",
      "acm:UpdateCertificateOptions",
      "cloudfront:DeleteDistribution",
      "cloudfront:UntagResource",
      "cloudfront:UpdateDistribution",
      "cognito-idp:CreateUserPoolClient",
      "cognito-idp:DeleteUserPoolClient",
      "cognito-idp:SetUserPoolMfaConfig",
      "cognito-idp:UntagResource",
      "cognito-idp:UpdateUserPool",
      "cognito-idp:UpdateUserPoolClient",
    ]
    resources = [local.certificate_arns, local.distribution_arns, local.user_pool_arns]
    condition {
      test     = "StringEquals"
      variable = "aws:ResourceTag/Project"
      values   = ["Skipli"]
    }
  }

  # A new resource has no ARN yet, so the tag in the request is the only limit.
  statement {
    sid = "CreateTaggedResources"
    actions = [
      "acm:RequestCertificate",
      "cloudfront:CreateDistribution",
      "cloudfront:CreateFunction",
      "cognito-idp:CreateUserPool",
    ]
    resources = ["*"]
    condition {
      test     = "StringEquals"
      variable = "aws:RequestTag/Project"
      values   = ["Skipli"]
    }
  }

  # Creating with tags needs the right to tag, when the resource has none yet. So
  # another project's resource can be taken over only if it has no tag Project.
  statement {
    sid       = "TagNewResources"
    actions   = ["acm:AddTagsToCertificate", "cloudfront:TagResource", "cognito-idp:TagResource"]
    resources = [local.certificate_arns, local.distribution_arns, local.user_pool_arns]
    condition {
      test     = "StringEqualsIfExists"
      variable = "aws:ResourceTag/Project"
      values   = ["Skipli"]
    }
    condition {
      test     = "StringEqualsIfExists"
      variable = "aws:RequestTag/Project"
      values   = ["Skipli"]
    }
  }

  statement {
    sid = "ManageEmailIdentity"
    actions = [
      "ses:CreateEmailIdentity",
      "ses:DeleteEmailIdentity",
      "ses:PutEmailIdentityConfigurationSetAttributes",
      "ses:PutEmailIdentityDkimSigningAttributes",
      "ses:TagResource",
      "ses:UntagResource",
    ]
    resources = [local.email_identity_arn]
  }

  dynamic "statement" {
    for_each = local.is_dev ? [1] : []
    content {
      sid = "ManageE2eMailBucket"
      actions = [
        "s3:CreateBucket",
        "s3:DeleteBucket",
        "s3:DeleteBucketPolicy",
        "s3:ListBucketVersions",
        "s3:PutBucketPolicy",
        "s3:PutBucketPublicAccessBlock",
        "s3:PutEncryptionConfiguration",
        "s3:PutLifecycleConfiguration",
        "s3:TagResource",
        "s3:UntagResource",
      ]
      resources = [local.e2e_bucket_arn]
    }
  }

  # Terraform empties the bucket before it deletes it.
  dynamic "statement" {
    for_each = local.is_dev ? [1] : []
    content {
      sid       = "EmptyE2eMailBucket"
      actions   = ["s3:DeleteObject", "s3:DeleteObjectVersion"]
      resources = ["${local.e2e_bucket_arn}/*"]
    }
  }

  # AWS lets no resource be named for receipt rules.
  dynamic "statement" {
    for_each = local.is_dev ? [1] : []
    content {
      sid = "ManageE2eReceiptRules"
      actions = [
        "ses:CreateReceiptRule",
        "ses:CreateReceiptRuleSet",
        "ses:DeleteReceiptRule",
        "ses:DeleteReceiptRuleSet",
        "ses:SetActiveReceiptRuleSet",
        "ses:UpdateReceiptRule",
      ]
      resources = ["*"]
    }
  }
}

# Nothing above allows any of this. It is denied as well, so that a right which is
# added later, or a bucket policy, cannot open it.
data "aws_iam_policy_document" "protect_bootstrap" {
  statement {
    sid    = "KeepBootstrapIdentities"
    effect = "Deny"
    actions = [
      "iam:Add*",
      "iam:Attach*",
      "iam:Create*",
      "iam:Delete*",
      "iam:Detach*",
      "iam:PassRole",
      "iam:Put*",
      "iam:Remove*",
      "iam:Set*",
      "iam:Tag*",
      "iam:Untag*",
      "iam:Update*",
    ]
    resources = [
      "${local.iam}:role/Github*",
      "${local.iam}:role/SkipliDns*",
      local.role_boundary_arn,
      "${local.iam}:policy/${local.read_policy_name}",
      "${local.iam}:oidc-provider/*",
    ]
  }

  statement {
    sid       = "KeepBoundary"
    effect    = "Deny"
    actions   = ["iam:DeleteRolePermissionsBoundary"]
    resources = ["*"]
  }

  statement {
    sid       = "KeepBootstrapState"
    effect    = "Deny"
    actions   = ["s3:*"]
    resources = ["${local.state_bucket_arn}/bootstrap/*"]
  }

  statement {
    sid    = "KeepStateBucketSettings"
    effect = "Deny"
    actions = [
      "s3:DeleteBucket*",
      "s3:PutBucket*",
      "s3:PutEncryptionConfiguration",
      "s3:PutLifecycleConfiguration",
      "s3:PutReplicationConfiguration",
    ]
    resources = [local.state_bucket_arn]
  }
}
