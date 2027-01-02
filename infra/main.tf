provider "aws" {
  region = var.region
  default_tags {
    tags = {
      Project     = "Skipli"
      Environment = var.environment
      ManagedBy   = "terraform"
    }
  }
}

provider "aws" {
  alias  = "dns"
  region = "us-east-1"
  assume_role {
    # A plan only reads the zone, so only an apply gets the role that writes.
    role_arn = terraform.applying ? var.dns_role_arn : var.dns_read_role_arn
  }
}

data "aws_s3_bucket" "state" {
  bucket = var.state_bucket
  region = var.state_region
}
