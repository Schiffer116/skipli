variable "region" {
  description = "Region of the benchmark environment. Its user pool is always in us-east-1."
  type        = string
}

variable "server_counts" {
  description = "Server counts to measure, one after the other. The largest is created once; smaller counts use a part of it."
  type        = list(number)
  default     = [1]

  # Systems Manager, which collects the results, reaches 50 servers at once.
  validation {
    condition     = length(var.server_counts) > 0 && alltrue([for count in var.server_counts : count >= 1 && count <= 50 && floor(count) == count])
    error_message = "Give at least one server count, each a whole number from 1 to 50."
  }
}

variable "server_instance_type" {
  description = "Must be an arm64 type with one processor core, as the API binary is built for arm64 and capacity is to grow with the number of servers."
  type        = string
  default     = "c7g.medium"

  # Only the medium size of the types that are not burstable has one core:
  # even t4g.nano has two.
  validation {
    condition     = can(regex("^[cmr][6-9]g[a-z]*\\.medium$", var.server_instance_type))
    error_message = "A server must have one core (c7g.medium, or another c, m or r Graviton type of size medium). The Benchmark measures how Capacity grows with more small servers, so reach a higher rate with server_counts, not with a larger server."
  }
}

variable "server_purchase_option" {
  description = "on-demand or spot. Spot servers are cheaper and have an account limit of their own, but AWS may reclaim them, which makes the Benchmark invalid."
  type        = string
  default     = "on-demand"

  validation {
    condition     = contains(["on-demand", "spot"], var.server_purchase_option)
    error_message = "Must be on-demand or spot."
  }
}

variable "load_generator_instance_type" {
  description = "Must be an arm64 type, large enough that the servers reach their limit first. Always On-Demand."
  type        = string
  default     = "c7g.2xlarge"
}

variable "request_rate" {
  description = "Requests per second to hold for hold_seconds on the one count of server_counts. Null finds the Capacity of every count instead."
  type        = number
  default     = null

  validation {
    condition     = var.request_rate == null ? true : var.request_rate >= 2 && floor(var.request_rate) == var.request_rate && length(var.server_counts) == 1
    error_message = "A request rate must be a whole number of at least 2, and needs exactly one server count."
  }
}

variable "hold_seconds" {
  description = "How long to hold request_rate."
  type        = number
  default     = 300

  validation {
    condition     = var.hold_seconds >= 10 && var.hold_seconds <= 3000 && floor(var.hold_seconds) == var.hold_seconds
    error_message = "Must be from 10 to 3000, as the users' sign-in lasts an hour."
  }
}

variable "profile_seconds" {
  description = "Length of the profiles that each server records at the end of every load step. 0 turns profiling off."
  type        = number
  default     = 20

  validation {
    condition     = var.profile_seconds >= 0 && var.profile_seconds <= 60 && floor(var.profile_seconds) == var.profile_seconds
    error_message = "Must be from 0 to 60, the length of a load step."
  }
}

variable "request_log_share" {
  description = "Share of the successful requests that each server logs. Slow requests, refusals, warnings and errors are always logged."
  type        = number
  default     = 0.001

  validation {
    condition     = var.request_log_share >= 0 && var.request_log_share <= 1
    error_message = "Must be from 0 to 1."
  }
}

variable "table_maximum_read_units" {
  description = "Read units per second above which the table refuses requests, which bounds its cost."
  type        = number
  default     = 40000
}

variable "table_maximum_write_units" {
  description = "Write units per second above which the table refuses requests, which bounds its cost."
  type        = number
  default     = 3000
}

variable "table_warm_read_units" {
  description = "Read units per second the new table can serve at once. Charged once for what exceeds 12,000, which every new table can serve. Null leaves it at that."
  type        = number
  default     = null

  validation {
    condition     = var.table_warm_read_units == null ? true : var.table_warm_read_units >= 12000
    error_message = "Must be at least 12000, which every new table can serve."
  }
}

variable "table_warm_write_units" {
  description = "Write units per second the new table can serve at once. Charged once for what exceeds 4,000, which every new table can serve. Null leaves it at that."
  type        = number
  default     = null

  validation {
    condition     = var.table_warm_write_units == null ? true : var.table_warm_write_units >= 4000
    error_message = "Must be at least 4000, which every new table can serve."
  }
}
