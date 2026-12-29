# The same keys and index as the Skipli table in infra/api.tf, without its
# throughput limits, which would be reached long before the server's own.
resource "aws_dynamodb_table" "benchmark" {
  name         = "SkipliBenchmark"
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
  }
}

resource "aws_s3_bucket" "benchmark" {
  bucket        = "skipli-benchmark-${data.aws_caller_identity.current.account_id}"
  force_destroy = true
}

resource "aws_s3_bucket_public_access_block" "benchmark" {
  bucket                  = aws_s3_bucket.benchmark.id
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}

data "archive_file" "api" {
  type        = "zip"
  source_file = "${path.module}/../../api/bin/bootstrap"
  output_path = "${path.module}/build/api.zip"
}

resource "aws_s3_object" "api" {
  bucket      = aws_s3_bucket.benchmark.id
  key         = "artifacts/api.zip"
  source      = data.archive_file.api.output_path
  source_hash = data.archive_file.api.output_md5
}

resource "aws_s3_object" "script" {
  for_each    = toset(["record_utilization.sh", "run_load_steps.sh", "workload.js"])
  bucket      = aws_s3_bucket.benchmark.id
  key         = "artifacts/${each.key}"
  source      = "${path.module}/../../benchmark/${each.key}"
  source_hash = filemd5("${path.module}/../../benchmark/${each.key}")
}
