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
  description = "Production account that may assume the DNS role. Development only."
  type        = string
  default     = ""
}
