variable "environment" {
  description = "dev or prod; tags every resource."
  type        = string
}

variable "region" {
  description = "Region of the API, table and UI distribution. The user pool, certificate and SES identity are always in us-east-1."
  type        = string
}

variable "state_bucket" {
  description = "Bucket holding this environment's Terraform state. The UI is also served from its ui/ prefix."
  type        = string
}

variable "state_region" {
  description = "Region of state_bucket."
  type        = string
}

variable "dns_role_arn" {
  description = "Role in the Development account that may change this environment's records in the hosted zone, which both environments share."
  type        = string
}

variable "dns_read_role_arn" {
  description = "Role in the Development account that may read the hosted zone."
  type        = string
}

variable "email_from_name" {
  description = "Sender name on sign-in and invitation emails."
  type        = string
}

variable "local_dev_principals" {
  description = "IAM principals that may assume the API's role, to run the API locally against this environment."
  type        = list(string)
  default     = []
}

variable "ui_domain" {
  description = "Domain the app is served on."
  type        = string
}

# Abuse limits for the public API. API Gateway throttles are account-wide per
# route rather than per client. Reserved concurrency, when set, caps how many
# copies of the Lambda run at once, which bounds cost if the API is flooded;
# neither environment sets it.
variable "api_throttle_rate_limit" {
  description = "Steady-state requests per second allowed across every HTTP API route."
  type        = number
  default     = 25
}

variable "api_throttle_burst_limit" {
  description = "Burst of requests allowed across every HTTP API route."
  type        = number
  default     = 50
}

variable "auth_send_throttle_rate_limit" {
  description = "Steady-state requests per second allowed on POST /api/auth/send, which sends a sign-in email."
  type        = number
  default     = 1
}

variable "auth_send_throttle_burst_limit" {
  description = "Burst of requests allowed on POST /api/auth/send."
  type        = number
  default     = 5
}

variable "api_reserved_concurrency" {
  description = "Maximum concurrent executions of the API Lambda, which serves both the HTTP and the WebSocket API."
  type        = number
  default     = null
}

variable "board_decoder" {
  description = "What decodes a board read from DynamoDB: direct, the API's own decoder, or sdk, the slower one of the AWS SDK, if the other goes wrong."
  type        = string
  default     = "direct"

  validation {
    condition     = contains(["direct", "sdk"], var.board_decoder)
    error_message = "board_decoder must be direct or sdk."
  }
}

variable "e2e_mail" {
  description = "Receive sign-in mail for the E2E test address. Development only."
  type        = bool
  default     = false
}


variable "hosted_zone" {
  description = "Route 53 zone the app's domains are in."
  type        = string
  default     = "schifferarchitecture.com"
}

variable "private_link_version" {
  description = "Create a private link, which lets a device into this environment while public_access is false. Another number makes a new link and shuts out every device that used the old one."
  type        = number
  default     = null
}

variable "public_access" {
  description = "Whether anyone on the internet may use this environment. If false, only devices that have opened the private link are answered."
  type        = bool
  default     = true

  validation {
    condition     = var.public_access || var.private_link_version != null
    error_message = "public_access can be false only with private_link_version set, or nobody could reach the site."
  }
}
