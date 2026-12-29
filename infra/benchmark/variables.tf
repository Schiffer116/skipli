variable "region" {
  description = "Region of the benchmark environment. Its user pool is always in us-east-1."
  type        = string
}

variable "server_instance_type" {
  description = "Must be an arm64 type, as the API binary is built for arm64. Burstable types (t4g) give less repeatable results."
  type        = string
  default     = "c7g.medium"
}

variable "load_generator_instance_type" {
  description = "Must be an arm64 type, large enough that the server reaches its limit first."
  type        = string
  default     = "c7g.xlarge"
}
