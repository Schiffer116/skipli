data "aws_ssm_parameter" "amazon_linux" {
  name = "/aws/service/ami-amazon-linux-latest/al2023-ami-kernel-default-arm64"
}

data "aws_iam_policy_document" "assume_role" {
  statement {
    actions = ["sts:AssumeRole"]

    principals {
      type        = "Service"
      identifiers = ["ec2.amazonaws.com"]
    }
  }
}

data "aws_iam_policy_document" "bucket_access" {
  statement {
    actions   = ["s3:GetObject"]
    resources = ["${aws_s3_bucket.benchmark.arn}/artifacts/*"]
  }

  statement {
    actions   = ["s3:PutObject"]
    resources = ["${aws_s3_bucket.benchmark.arn}/results/*"]
  }
}

data "aws_iam_policy_document" "table_access" {
  statement {
    actions = [
      "dynamodb:BatchGetItem",
      "dynamodb:BatchWriteItem",
      "dynamodb:ConditionCheckItem",
      "dynamodb:DeleteItem",
      "dynamodb:GetItem",
      "dynamodb:PutItem",
      "dynamodb:UpdateItem",
      "dynamodb:Query",
    ]
    resources = [
      aws_dynamodb_table.benchmark.arn,
      "${aws_dynamodb_table.benchmark.arn}/*",
    ]
  }
}

data "aws_iam_policy_document" "password_access" {
  statement {
    actions   = ["ssm:GetParameter"]
    resources = [aws_ssm_parameter.user_password.arn]
  }
}

resource "aws_iam_role" "instance" {
  for_each           = toset(["Server", "LoadGenerator"])
  name               = "SkipliBenchmark${each.key}"
  assume_role_policy = data.aws_iam_policy_document.assume_role.json
}

resource "aws_iam_role_policy" "bucket_access" {
  for_each = aws_iam_role.instance
  name     = "BenchmarkBucketAccess"
  role     = each.value.id
  policy   = data.aws_iam_policy_document.bucket_access.json
}

resource "aws_iam_role_policy" "table_access" {
  name   = "BenchmarkTableAccess"
  role   = aws_iam_role.instance["Server"].id
  policy = data.aws_iam_policy_document.table_access.json
}

resource "aws_iam_role_policy" "password_access" {
  name   = "BenchmarkPasswordAccess"
  role   = aws_iam_role.instance["LoadGenerator"].id
  policy = data.aws_iam_policy_document.password_access.json
}

# Session Manager is the only way in, for diagnosing a failed Benchmark.
resource "aws_iam_role_policy_attachment" "session_manager" {
  for_each   = aws_iam_role.instance
  role       = each.value.name
  policy_arn = "arn:aws:iam::aws:policy/AmazonSSMManagedInstanceCore"
}

resource "aws_iam_instance_profile" "instance" {
  for_each = aws_iam_role.instance
  name     = each.value.name
  role     = each.value.name
}

resource "aws_instance" "server" {
  count                  = max(var.server_counts...)
  ami                    = data.aws_ssm_parameter.amazon_linux.insecure_value
  instance_type          = var.server_instance_type
  subnet_id              = aws_subnet.benchmark.id
  vpc_security_group_ids = [aws_security_group.server.id]
  iam_instance_profile   = aws_iam_instance_profile.instance["Server"].name

  dynamic "instance_market_options" {
    for_each = var.server_purchase_option == "spot" ? [1] : []
    content {
      market_type = "spot"
      spot_options {
        spot_instance_type             = "one-time"
        instance_interruption_behavior = "terminate"
      }
    }
  }

  # Each instance shuts itself down after two hours; this makes that final.
  instance_initiated_shutdown_behavior = "terminate"
  user_data_replace_on_change          = true
  user_data = templatefile("${path.module}/server_user_data.sh.tftpl", {
    server_number       = count.index + 1
    profiling           = var.profile_seconds > 0
    request_log_share   = var.request_log_share
    bucket              = aws_s3_bucket.benchmark.id
    region              = var.region
    table_name          = aws_dynamodb_table.benchmark.name
    user_pool_id        = aws_cognito_user_pool.benchmark.id
    user_pool_client_id = aws_cognito_user_pool_client.benchmark.id
  })

  metadata_options {
    http_tokens                 = "required"
    http_put_response_hop_limit = 1
  }

  root_block_device {
    volume_type = "gp3"
    encrypted   = true
  }

  depends_on = [
    aws_iam_role_policy.bucket_access,
    aws_iam_role_policy.table_access,
    aws_route_table_association.benchmark,
    aws_s3_object.api,
    aws_s3_object.script,
    aws_vpc_endpoint.gateway,
    aws_vpc_security_group_egress_rule.https,
  ]

  tags = { Name = "skipli-benchmark-server-${count.index + 1}" }
}

locals {
  # The same assumption as in benchmark/compare_revisions.sh.
  unchanged_share = jsondecode(file("${path.module}/../../api/internal/workload/settings.json")).unchangedShare.realistic
}

resource "aws_instance" "load_generator" {
  ami                    = data.aws_ssm_parameter.amazon_linux.insecure_value
  instance_type          = var.load_generator_instance_type
  subnet_id              = aws_subnet.benchmark.id
  vpc_security_group_ids = [aws_security_group.load_generator.id]
  iam_instance_profile   = aws_iam_instance_profile.instance["LoadGenerator"].name

  instance_initiated_shutdown_behavior = "terminate"
  user_data_replace_on_change          = true
  user_data = templatefile("${path.module}/load_generator_user_data.sh.tftpl", {
    bucket              = aws_s3_bucket.benchmark.id
    region              = var.region
    server_addresses    = join(" ", aws_instance.server[*].private_ip)
    server_counts       = join(" ", var.server_counts)
    request_rate        = var.request_rate == null ? "" : var.request_rate
    hold_seconds        = var.hold_seconds
    profile_seconds     = var.profile_seconds
    user_count          = local.user_count
    unchanged_share     = local.unchanged_share
    password_parameter  = aws_ssm_parameter.user_password.name
    user_pool_client_id = aws_cognito_user_pool_client.benchmark.id
  })

  metadata_options {
    http_tokens                 = "required"
    http_put_response_hop_limit = 1
  }

  root_block_device {
    volume_type = "gp3"
    encrypted   = true
  }

  depends_on = [
    aws_cognito_user.benchmark,
    aws_iam_role_policy.password_access,
    aws_vpc_security_group_egress_rule.api,
    aws_vpc_security_group_ingress_rule.api,
    aws_vpc_security_group_egress_rule.profiles,
    aws_vpc_security_group_ingress_rule.profiles,
  ]

  tags = { Name = "skipli-benchmark-load-generator" }
}
