output "apply_role_arn" {
  value = aws_iam_role.apply.arn
}

output "plan_role_arn" {
  value = one(aws_iam_role.plan[*].arn)
}

output "state_bucket" {
  value = aws_s3_bucket.state.bucket
}

output "dns_role_arns" {
  value = { for name, role in aws_iam_role.environment_dns : name => role.arn }
}
