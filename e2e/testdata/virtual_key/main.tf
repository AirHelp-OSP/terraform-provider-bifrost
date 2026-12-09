terraform {
  required_providers {
    bifrost = {
      source = "registry.terraform.io/airhelp-osp/bifrost"
    }
  }
}

variable "endpoint" {
  type = string
}

variable "username" {
  type = string
}

variable "password" {
  type      = string
  sensitive = true
}

variable "vk_name" {
  type = string
}

variable "description" {
  type    = string
  default = "e2e test key"
}

variable "budget_limit" {
  type    = number
  default = 100
}

variable "calendar_aligned" {
  type    = bool
  default = false
}

variable "content_logging" {
  type    = string
  default = null
}

variable "metadata" {
  type    = map(string)
  default = null
}

provider "bifrost" {
  endpoint = var.endpoint
  username = var.username
  password = var.password
}

resource "bifrost_virtual_key" "test" {
  name             = var.vk_name
  description      = var.description
  is_active        = true
  calendar_aligned = var.calendar_aligned
  content_logging  = var.content_logging
  metadata         = var.metadata

  budgets = [
    {
      max_limit      = var.budget_limit
      reset_duration = "1M"
    },
  ]
}

output "vk_id" {
  value = bifrost_virtual_key.test.id
}

output "vk_value" {
  value     = bifrost_virtual_key.test.value
  sensitive = true
}

output "description" {
  value = bifrost_virtual_key.test.description
}

output "budget_limit" {
  value = bifrost_virtual_key.test.budgets[0].max_limit
}
