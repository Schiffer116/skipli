output "deploy_role_arn" {
  value = aws_iam_role.deploy.arn
}

output "state_bucket" {
  value = aws_s3_bucket.state.bucket
}

output "dns_role_arn" {
  value = local.is_dev ? aws_iam_role.dns[0].arn : null
}
