output "region" {
  value = var.region
}

output "bucket" {
  value = aws_s3_bucket.benchmark.id
}

output "table_name" {
  value = aws_dynamodb_table.benchmark.name
}

output "server_instance_ids" {
  description = "In the order of the servers' numbers."
  value       = aws_instance.server[*].id
}

# Known before anything is created, for the estimate of the cost, and kept with
# the results, for the report.
output "settings" {
  value = {
    region                       = var.region
    server_counts                = var.server_counts
    server_instance_type         = var.server_instance_type
    server_purchase_option       = var.server_purchase_option
    load_generator_instance_type = var.load_generator_instance_type
    request_rate                 = var.request_rate
    hold_seconds                 = var.hold_seconds
    profile_seconds              = var.profile_seconds
    table_maximum_read_units     = var.table_maximum_read_units
    table_maximum_write_units    = var.table_maximum_write_units
    table_warm_read_units        = var.table_warm_read_units
    table_warm_write_units       = var.table_warm_write_units
    unchanged_share              = local.unchanged_share
  }
}
