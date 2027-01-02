# Keep all of these until both environments have applied them.

# infra/bootstrap manages the state bucket's policy now. Terraform only forgets it
# here: without it CloudFront could not read the UI.
removed {
  from = aws_s3_bucket_policy.ui_origin
  lifecycle {
    destroy = false
  }
}

# Its name before, which Production's state may still have.
removed {
  from = aws_s3_bucket_policy.b
  lifecycle {
    destroy = false
  }
}

# Renamed resources.
moved {
  from = aws_route53_record.domain_record
  to   = aws_route53_record.certificate_validation
}

moved {
  from = aws_acm_certificate_validation.certificate_validation
  to   = aws_acm_certificate_validation.ui_domain
}

moved {
  from = aws_lambda_permission.apigw
  to   = aws_lambda_permission.http_api
}

moved {
  from = aws_cloudfront_origin_access_control.default
  to   = aws_cloudfront_origin_access_control.ui
}
