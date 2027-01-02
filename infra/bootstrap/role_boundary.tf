# The most that a role created by infra/ can ever do, whatever policies it is
# given: what the API's Lambda needs. It grants nothing by itself. Without it,
# whoever may write a role's policy could make that role an administrator and run
# code as it.
data "aws_iam_policy_document" "role_boundary" {
  statement {
    sid = "Table"
    actions = [
      "dynamodb:BatchGetItem",
      "dynamodb:BatchWriteItem",
      "dynamodb:ConditionCheckItem",
      "dynamodb:DeleteItem",
      "dynamodb:GetItem",
      "dynamodb:PutItem",
      "dynamodb:Query",
      "dynamodb:UpdateItem",
    ]
    resources = [local.table_arn, "${local.table_arn}/*"]
  }

  # The pool's id is generated, so its ARN is not known here.
  statement {
    sid       = "Accounts"
    actions   = ["cognito-idp:AdminCreateUser", "cognito-idp:AdminGetUser", "cognito-idp:AdminSetUserPassword"]
    resources = [local.user_pool_arns]
  }

  statement {
    sid       = "Email"
    actions   = ["ses:SendEmail"]
    resources = [local.email_identity_arn]
    condition {
      test     = "StringEquals"
      variable = "ses:FromAddress"
      values   = ["no-reply@${var.hosted_zone}"]
    }
  }

  # The API's id is generated.
  statement {
    sid       = "WebSockets"
    actions   = ["execute-api:ManageConnections"]
    resources = ["arn:aws:execute-api:${var.state_region}:${local.account_id}:*/*"]
  }

  statement {
    sid       = "Logs"
    actions   = ["logs:CreateLogGroup", "logs:CreateLogStream", "logs:PutLogEvents"]
    resources = flatten([for name in concat(["SkipliAPI"], local.retired_functions) : ["${local.logs_arn}/${name}", "${local.logs_arn}/${name}:*"]])
  }

  # The function decrypts its variables at each start, as this role and with the
  # account's key for Lambda. That key's own policy allows it, but a boundary that
  # leaves it out could still refuse it, and the function would not start.
  statement {
    sid       = "FunctionVariables"
    actions   = ["kms:Decrypt"]
    resources = ["arn:aws:kms:${var.state_region}:${local.account_id}:key/*"]
    condition {
      test     = "StringEquals"
      variable = "kms:EncryptionContext:aws:lambda:FunctionArn"
      values   = [for name in concat(["SkipliAPI"], local.retired_functions) : "${local.lambda_arn}:${name}"]
    }
  }
}

resource "aws_iam_policy" "role_boundary" {
  name        = local.role_boundary_name
  description = "The most that a role created by infra/ can do."
  policy      = data.aws_iam_policy_document.role_boundary.json
}
