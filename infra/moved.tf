# Renamed resources. Keep these until both environments have applied them.
moved {
  from = aws_s3_bucket_policy.b
  to   = aws_s3_bucket_policy.ui_origin
}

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
