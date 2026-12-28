output "region" {
  value = var.region
}

output "user_pool_id" {
  value = aws_cognito_user_pool.skipli.id
}

output "user_pool_client_id" {
  value = aws_cognito_user_pool_client.skipli.id
}

output "e2e_mail_address" {
  value = var.e2e_mail ? "e2e@${local.e2e_mail_domain}" : null
}

output "e2e_mail_bucket" {
  value = var.e2e_mail ? aws_s3_bucket.e2e_mail[0].id : null
}

