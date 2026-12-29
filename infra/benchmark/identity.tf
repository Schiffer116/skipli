# A user pool of its own, so no test user ever exists in a real one. It is in
# us-east-1 like the real pools.
locals {
  user_count = 50
}

resource "aws_cognito_user_pool" "benchmark" {
  region              = "us-east-1"
  name                = "skipli-benchmark"
  username_attributes = ["email"]

  admin_create_user_config {
    allow_admin_create_user_only = true
  }
}

resource "aws_cognito_user_pool_client" "benchmark" {
  region              = "us-east-1"
  name                = "skipli-benchmark"
  user_pool_id        = aws_cognito_user_pool.benchmark.id
  explicit_auth_flows = ["ALLOW_USER_PASSWORD_AUTH", "ALLOW_REFRESH_TOKEN_AUTH"]
  id_token_validity   = 1
}

# No symbols, so it needs no quoting on the load generator; the numbered prefix
# satisfies the pool's password policy.
resource "random_password" "user" {
  length  = 32
  special = false
}

locals {
  user_password = "Aa1-${random_password.user.result}"
}

# The load generator reads it from here at boot. In its user data, anyone who
# may describe the instance could read it.
resource "aws_ssm_parameter" "user_password" {
  name        = "/skipli-benchmark/user-password"
  description = "Password of every user in the skipli-benchmark user pool"
  type        = "SecureString"
  value       = local.user_password
}

resource "aws_cognito_user" "benchmark" {
  count          = local.user_count
  region         = "us-east-1"
  user_pool_id   = aws_cognito_user_pool.benchmark.id
  username       = "user${count.index}@benchmark.invalid"
  password       = local.user_password
  message_action = "SUPPRESS"

  attributes = {
    email          = "user${count.index}@benchmark.invalid"
    email_verified = true
  }
}
