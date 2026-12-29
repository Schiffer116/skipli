# A Server Deployment and the load generator that benchmarks it (GLOSSARY.md).
# benchmark/run_benchmark.sh creates all of this for one Benchmark and destroys
# it afterwards. It shares nothing with the Serverless Deployment.
provider "aws" {
  region = var.region
  default_tags {
    tags = {
      Project   = "Skipli"
      Component = "benchmark"
      ManagedBy = "terraform"
    }
  }
}

data "aws_caller_identity" "current" {}
