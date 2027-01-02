resource "aws_dynamodb_table" "skipli" {
  name         = "Skipli"
  billing_mode = "PAY_PER_REQUEST"
  hash_key     = "PK"
  range_key    = "SK"

  attribute {
    name = "PK"
    type = "S"
  }

  attribute {
    name = "SK"
    type = "S"
  }

  attribute {
    name = "Member"
    type = "S"
  }

  global_secondary_index {
    name = "Member"

    key_schema {
      attribute_name = "Member"
      key_type       = "HASH"
    }

    key_schema {
      attribute_name = "PK"
      key_type       = "RANGE"
    }

    projection_type = "KEYS_ONLY"

    on_demand_throughput {
      max_read_request_units  = 5
      max_write_request_units = 5
    }
  }

  on_demand_throughput {
    max_read_request_units  = 5
    max_write_request_units = 5
  }

  point_in_time_recovery {
    enabled = true
  }

  ttl {
    attribute_name = "ExpiresAt"
    enabled        = true
  }

  lifecycle {
    prevent_destroy = true
  }
}

data "aws_iam_policy_document" "api_assume_role" {
  statement {
    effect = "Allow"

    principals {
      type        = "Service"
      identifiers = ["lambda.amazonaws.com"]
    }

    dynamic "principals" {
      for_each = length(var.local_dev_principals) > 0 ? [1] : []
      content {
        type        = "AWS"
        identifiers = var.local_dev_principals
      }
    }

    actions = ["sts:AssumeRole"]
  }
}

data "aws_iam_policy_document" "dynamodb_access" {
  statement {
    effect = "Allow"

    actions = [
      "dynamodb:BatchGetItem",
      "dynamodb:BatchWriteItem",
      "dynamodb:ConditionCheckItem",
      "dynamodb:DeleteItem",
      "dynamodb:GetItem",
      "dynamodb:PutItem",
      "dynamodb:UpdateItem",
      "dynamodb:Query"
    ]

    resources = [
      aws_dynamodb_table.skipli.arn,
      "${aws_dynamodb_table.skipli.arn}/*"
    ]
  }
}

# infra/bootstrap creates it. The deploy may create and change only roles that
# have it, so every role here needs it. Reading it makes the plan fail, before
# anything changes, in an account where infra/bootstrap was not applied.
data "aws_iam_policy" "role_boundary" {
  arn = "arn:aws:iam::${data.aws_caller_identity.current.account_id}:policy/SkipliRoleBoundary"
}

resource "aws_iam_role" "lambda" {
  name                 = "SkipliLambdaExecutionRole"
  assume_role_policy   = data.aws_iam_policy_document.api_assume_role.json
  permissions_boundary = data.aws_iam_policy.role_boundary.arn
}

resource "aws_iam_role_policy_attachment" "logs" {
  role       = aws_iam_role.lambda.name
  policy_arn = "arn:aws:iam::aws:policy/service-role/AWSLambdaBasicExecutionRole"
}

resource "aws_iam_role_policy" "dynamodb_access" {
  name   = "SkipliDynamoDBAccess"
  role   = aws_iam_role.lambda.id
  policy = data.aws_iam_policy_document.dynamodb_access.json
}

data "aws_iam_policy_document" "cognito_access" {
  statement {
    effect    = "Allow"
    actions   = ["cognito-idp:AdminCreateUser", "cognito-idp:AdminSetUserPassword", "cognito-idp:AdminGetUser"]
    resources = [aws_cognito_user_pool.skipli.arn]
  }
}

resource "aws_iam_role_policy" "cognito_access" {
  name   = "SkipliCognitoAccess"
  role   = aws_iam_role.lambda.id
  policy = data.aws_iam_policy_document.cognito_access.json
}

data "aws_iam_policy_document" "email_access" {
  statement {
    effect    = "Allow"
    actions   = ["ses:SendEmail"]
    resources = [aws_sesv2_email_identity.domain.arn]

    condition {
      test     = "StringEquals"
      variable = "ses:FromAddress"
      values   = [local.email_address]
    }
  }
}

resource "aws_iam_role_policy" "email_access" {
  name   = "SkipliEmailAccess"
  role   = aws_iam_role.lambda.id
  policy = data.aws_iam_policy_document.email_access.json
}

data "aws_iam_policy_document" "realtime_access" {
  statement {
    effect    = "Allow"
    actions   = ["execute-api:ManageConnections"]
    resources = ["${aws_apigatewayv2_api.realtime.execution_arn}/*"]
  }
}

resource "aws_iam_role_policy" "realtime_access" {
  name   = "SkipliRealtimeAccess"
  role   = aws_iam_role.lambda.id
  policy = data.aws_iam_policy_document.realtime_access.json
}

data "archive_file" "api" {
  type        = "zip"
  source_file = "${path.module}/../api/bin/bootstrap"
  output_path = "${path.module}/../api/bin/api.zip"
}

locals {
  api_function_name  = "SkipliAPI"
  api_log_group_name = "/aws/lambda/${local.api_function_name}"
}

# Lambda creates its log group at the first run if nobody else has, and then
# keeps the logs for ever. So the group may exist before Terraform knows it, or
# not, as in a new environment: import it only if it is there.
data "aws_cloudwatch_log_groups" "api" {
  log_group_name_prefix = local.api_log_group_name
}

import {
  for_each = setintersection(data.aws_cloudwatch_log_groups.api.log_group_names, [local.api_log_group_name])
  to       = aws_cloudwatch_log_group.api
  id       = each.value
}

resource "aws_cloudwatch_log_group" "api" {
  name              = local.api_log_group_name
  retention_in_days = 30

  # Undoing this, or deploying an older release, leaves the group and its logs.
  skip_destroy = true

  # An existing group keeps its tags, so that only the retention changes.
  lifecycle {
    ignore_changes = [tags, tags_all]
  }
}

# One function serves both the HTTP API and the WebSocket API; it tells their
# events apart by shape (api/cmd/skipli).
resource "aws_lambda_function" "skipli" {
  filename      = data.archive_file.api.output_path
  function_name = local.api_function_name
  role          = aws_iam_role.lambda.arn

  # Custom runtimes run the file named bootstrap, whatever the handler says.
  handler          = "bootstrap"
  runtime          = "provided.al2023"
  architectures    = ["arm64"]
  source_code_hash = data.archive_file.api.output_base64sha256

  reserved_concurrent_executions = var.api_reserved_concurrency

  # CPU comes with memory: at the default 128 MB a cold start and each new TLS
  # connection to DynamoDB and Cognito crawl, and opening a board or making a
  # Board change waits on it.
  memory_size = 512

  environment {
    variables = merge({
      USER_POOL_ID        = aws_cognito_user_pool.skipli.id
      USER_POOL_CLIENT_ID = aws_cognito_user_pool_client.skipli.id
      TABLE_NAME          = aws_dynamodb_table.skipli.name
      BOARD_DECODER       = var.board_decoder
      # Invitation emails: whom they are from, and the app they link to.
      EMAIL_FROM = local.email_sender
      APP_URL    = "https://${var.ui_domain}"
      # Where the HTTP handlers push what they save to a board's WebSockets.
      REALTIME_ENDPOINT = replace(aws_apigatewayv2_stage.realtime.invoke_url, "wss://", "https://")
    }, var.public_access ? {} : { ORIGIN_SECRET = random_password.origin_secret[0].result })
  }

  # In a new environment, or the first run could create the group first.
  depends_on = [aws_cloudwatch_log_group.api]
}

# The HTTP API is declared piece by piece rather than through quick create
# (target), because AWS does not let Terraform manage a quick-created $default
# stage, and that stage is where the throttling lives. Replacing the API gives it
# a new id and hostname; create_before_destroy keeps the old one serving until
# CloudFront points at the new one.
resource "aws_apigatewayv2_api" "skipli" {
  name          = "skipli"
  protocol_type = "HTTP"

  lifecycle {
    create_before_destroy = true
  }
}

resource "aws_apigatewayv2_integration" "skipli" {
  api_id                 = aws_apigatewayv2_api.skipli.id
  integration_type       = "AWS_PROXY"
  integration_method     = "POST"
  integration_uri        = aws_lambda_function.skipli.invoke_arn
  payload_format_version = "2.0"
}

resource "aws_apigatewayv2_route" "default" {
  api_id    = aws_apigatewayv2_api.skipli.id
  route_key = "$default"
  target    = "integrations/${aws_apigatewayv2_integration.skipli.id}"
}

# Per-route throttling needs a route of its own, so POST /api/auth/send gets one
# pointing at the same Lambda; every other request still falls to $default.
resource "aws_apigatewayv2_route" "auth_send" {
  api_id    = aws_apigatewayv2_api.skipli.id
  route_key = "POST /api/auth/send"
  target    = "integrations/${aws_apigatewayv2_integration.skipli.id}"
}

resource "aws_apigatewayv2_stage" "skipli" {
  api_id      = aws_apigatewayv2_api.skipli.id
  name        = "$default"
  auto_deploy = true

  default_route_settings {
    throttling_rate_limit  = var.api_throttle_rate_limit
    throttling_burst_limit = var.api_throttle_burst_limit
  }

  route_settings {
    route_key              = aws_apigatewayv2_route.auth_send.route_key
    throttling_rate_limit  = var.auth_send_throttle_rate_limit
    throttling_burst_limit = var.auth_send_throttle_burst_limit
  }
}

resource "aws_lambda_permission" "http_api" {
  action        = "lambda:InvokeFunction"
  function_name = aws_lambda_function.skipli.function_name
  principal     = "apigateway.amazonaws.com"
  source_arn    = "${aws_apigatewayv2_api.skipli.execution_arn}/*/*"

  # The old API keeps invoking the Lambda until CloudFront moves off it.
  lifecycle {
    create_before_destroy = true
  }
}

resource "aws_apigatewayv2_api" "realtime" {
  name                       = "skipli-realtime"
  protocol_type              = "WEBSOCKET"
  route_selection_expression = "$request.body.action"
}

resource "aws_apigatewayv2_integration" "realtime" {
  api_id             = aws_apigatewayv2_api.realtime.id
  integration_type   = "AWS_PROXY"
  integration_method = "POST"
  integration_uri    = aws_lambda_function.skipli.invoke_arn
}

# The socket carries news out only: members connect and disconnect, and the app
# pings on $default to keep an idle connection open. Changes are HTTP requests.
resource "aws_apigatewayv2_route" "realtime" {
  for_each  = toset(["$connect", "$disconnect", "$default"])
  api_id    = aws_apigatewayv2_api.realtime.id
  route_key = each.key
  target    = "integrations/${aws_apigatewayv2_integration.realtime.id}"
}

resource "aws_apigatewayv2_stage" "realtime" {
  api_id      = aws_apigatewayv2_api.realtime.id
  name        = "ws"
  auto_deploy = true
}

resource "aws_lambda_permission" "realtime" {
  action        = "lambda:InvokeFunction"
  function_name = aws_lambda_function.skipli.function_name
  principal     = "apigateway.amazonaws.com"
  source_arn    = "${aws_apigatewayv2_api.realtime.execution_arn}/*"
}
