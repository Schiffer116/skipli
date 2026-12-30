data "aws_ec2_instance_type_offerings" "available" {
  for_each      = toset([var.server_instance_type, var.load_generator_instance_type])
  location_type = "availability-zone"

  filter {
    name   = "instance-type"
    values = [each.key]
  }
}

locals {
  # All instances share a zone, so the network between them adds as little
  # as possible to the response times.
  availability_zones = sort(setintersection([
    for offering in data.aws_ec2_instance_type_offerings.available : toset(offering.locations)
  ]...))
}

resource "aws_vpc" "benchmark" {
  cidr_block           = "10.20.0.0/16"
  enable_dns_support   = true
  enable_dns_hostnames = true

  tags = { Name = "skipli-benchmark" }
}

resource "aws_internet_gateway" "benchmark" {
  vpc_id = aws_vpc.benchmark.id

  tags = { Name = "skipli-benchmark" }
}

# Public addresses are for outbound traffic only (Cognito, packages): no
# security group rule admits anything from the internet. A NAT gateway would
# cost more than a few instances.
resource "aws_subnet" "benchmark" {
  vpc_id                  = aws_vpc.benchmark.id
  cidr_block              = "10.20.0.0/24"
  availability_zone       = local.availability_zones[0]
  map_public_ip_on_launch = true

  tags = { Name = "skipli-benchmark" }

  lifecycle {
    precondition {
      condition     = length(local.availability_zones) > 0
      error_message = "No availability zone in ${var.region} offers both ${var.server_instance_type} and ${var.load_generator_instance_type}."
    }
  }
}

resource "aws_route_table" "benchmark" {
  vpc_id = aws_vpc.benchmark.id

  route {
    cidr_block = "0.0.0.0/0"
    gateway_id = aws_internet_gateway.benchmark.id
  }

  tags = { Name = "skipli-benchmark" }
}

resource "aws_route_table_association" "benchmark" {
  subnet_id      = aws_subnet.benchmark.id
  route_table_id = aws_route_table.benchmark.id
}

resource "aws_vpc_endpoint" "gateway" {
  for_each          = toset(["dynamodb", "s3"])
  vpc_id            = aws_vpc.benchmark.id
  service_name      = "com.amazonaws.${var.region}.${each.key}"
  vpc_endpoint_type = "Gateway"
  route_table_ids   = [aws_route_table.benchmark.id]

  tags = { Name = "skipli-benchmark-${each.key}" }
}

resource "aws_security_group" "server" {
  name        = "skipli-benchmark-server"
  description = "Benchmarked servers"
  vpc_id      = aws_vpc.benchmark.id

  tags = { Name = "skipli-benchmark-server" }
}

resource "aws_security_group" "load_generator" {
  name        = "skipli-benchmark-load-generator"
  description = "Load generator, which accepts no connections"
  vpc_id      = aws_vpc.benchmark.id

  tags = { Name = "skipli-benchmark-load-generator" }
}

resource "aws_vpc_security_group_ingress_rule" "api" {
  security_group_id            = aws_security_group.server.id
  description                  = "API, from the load generator only"
  referenced_security_group_id = aws_security_group.load_generator.id
  ip_protocol                  = "tcp"
  from_port                    = 3000
  to_port                      = 3000
}

# Profiles have a port of their own, which only the load generator reaches.
resource "aws_vpc_security_group_ingress_rule" "profiles" {
  count                        = var.profile_seconds > 0 ? 1 : 0
  security_group_id            = aws_security_group.server.id
  description                  = "Profiles, from the load generator only"
  referenced_security_group_id = aws_security_group.load_generator.id
  ip_protocol                  = "tcp"
  from_port                    = 6060
  to_port                      = 6060
}

resource "aws_vpc_security_group_egress_rule" "profiles" {
  count                        = var.profile_seconds > 0 ? 1 : 0
  security_group_id            = aws_security_group.load_generator.id
  description                  = "Profiles of the benchmarked servers"
  referenced_security_group_id = aws_security_group.server.id
  ip_protocol                  = "tcp"
  from_port                    = 6060
  to_port                      = 6060
}

resource "aws_vpc_security_group_egress_rule" "https" {
  for_each = {
    server         = aws_security_group.server.id
    load_generator = aws_security_group.load_generator.id
  }
  security_group_id = each.value
  description       = "AWS APIs and packages"
  cidr_ipv4         = "0.0.0.0/0"
  ip_protocol       = "tcp"
  from_port         = 443
  to_port           = 443
}

resource "aws_vpc_security_group_egress_rule" "api" {
  security_group_id            = aws_security_group.load_generator.id
  description                  = "API of the benchmarked servers"
  referenced_security_group_id = aws_security_group.server.id
  ip_protocol                  = "tcp"
  from_port                    = 3000
  to_port                      = 3000
}
