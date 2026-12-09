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

variable "mcp_url" {
  type = string
}

variable "client_name" {
  type = string
}

variable "api_key" {
  type      = string
  sensitive = true
}

variable "tools" {
  type    = list(string)
  default = ["echo"]
}

variable "auto_tools" {
  type    = list(string)
  default = []
}

variable "tool_sync_interval" {
  type    = number
  default = 0
}

provider "bifrost" {
  endpoint = var.endpoint
  username = var.username
  password = var.password
}

resource "bifrost_mcp_client" "test" {
  name              = var.client_name
  connection_type   = "http"
  connection_string = var.mcp_url

  headers = {
    "X-Api-Key" = var.api_key
  }

  tools_to_execute      = var.tools
  tools_to_auto_execute = var.auto_tools
  tool_sync_interval    = var.tool_sync_interval
  tool_pricing = {
    echo = 0.25
  }
}

output "client_id" {
  value = bifrost_mcp_client.test.id
}

output "endpoint_slug" {
  value = bifrost_mcp_client.test.endpoint_slug
}
