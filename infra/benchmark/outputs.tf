output "region" {
  value = var.region
}

output "bucket" {
  value = aws_s3_bucket.benchmark.id
}

output "table_name" {
  value = aws_dynamodb_table.benchmark.name
}

output "server_instance_type" {
  value = var.server_instance_type
}

output "load_generator_instance_type" {
  value = var.load_generator_instance_type
}

output "server_instance_id" {
  value = aws_instance.server.id
}
