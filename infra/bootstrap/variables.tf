variable "environment" {
  description = "dev or prod. Development also owns the DNS role, the DMARC record and the master branch rules."
  type        = string
}

variable "state_region" {
  description = "Region of the state bucket this creates."
  type        = string
}

variable "github_token" {
  description = "Token that may manage the repository's environments, variables and rules."
  type        = string
  sensitive   = true
}

variable "github_owner" {
  description = "GitHub user or organization owning the repository."
  type        = string
  default     = "Schiffer116"
}

variable "github_repository" {
  description = "Repository name, without the owner."
  type        = string
  default     = "skipli"
}

variable "hosted_zone" {
  description = "Route 53 zone the app's domains are in."
  type        = string
  default     = "schifferarchitecture.com"
}

variable "production_account_id" {
  description = "Production account, whose deploy roles may assume the DNS roles. Development only."
  type        = string
  default     = ""
}

variable "development_account_id" {
  description = "Development account, which has the DNS roles. Production only."
  type        = string
  default     = ""
}

variable "local_administrator_arns" {
  description = "IAM principals that plan and apply infra/ of Development by hand, and so need its DNS roles. Development only."
  type        = list(string)
  default     = []
}

# Needed even if nobody uses it every day: without it, Production can be repaired
# only by its deploy.
variable "production_administrator_arns" {
  description = "IAM users or roles that plan and apply infra/ of Production by hand, and so need its DNS roles. Required in Development, not used in Production. For a role, its IAM ARN and not that of a session."
  type        = list(string)
  default     = []

  validation {
    condition     = var.environment != "dev" || length(var.production_administrator_arns) > 0
    error_message = "Development has the DNS roles of both environments, so name Production's administrator."
  }
  validation {
    condition = alltrue([
      for arn in var.production_administrator_arns :
      can(regex("^arn:aws:iam::${var.production_account_id}:(user|role)/[A-Za-z0-9+=,.@_/-]+$", arn))
    ])
    error_message = "Each must be the full ARN of one IAM user or role of the Production account, without wildcards."
  }
}

variable "development_domain_key_tokens" {
  description = "DKIM tokens of Development's SES identity, as in its DNS records. Development only."
  type        = list(string)
  default     = []
}

variable "production_domain_key_tokens" {
  description = "DKIM tokens of Production's SES identity, as in its DNS records. Development only."
  type        = list(string)
  default     = []
}

variable "administrator_role_retained" {
  description = "Keep GithubDeployRole, the administrator that deployed before. Set it to false once the new roles have made a deploy."
  type        = bool
  default     = true
}

variable "shared_dns_role_retained" {
  description = "Keep SkipliDns, which GithubDeployRole of both accounts uses. Set it to false once neither account has that role. Development only."
  type        = bool
  default     = true
}

variable "state_bucket_policy_exists" {
  description = "Import the state bucket's policy instead of creating it. Set it to false for a new account."
  type        = bool
  default     = true
}
