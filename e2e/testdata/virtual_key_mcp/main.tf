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

variable "vk_name" {
  type = string
}

variable "client_name" {
  type = string
}

# null leaves the key's MCP access unmanaged.
variable "vk_mcp" {
  type = list(object({
    tools = list(string)
  }))
  default = null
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
  auth_type         = "none"
  tools_to_execute  = ["*"]
}

resource "bifrost_virtual_key" "test" {
  name = var.vk_name

  mcp_configs = var.vk_mcp == null ? null : [
    for c in var.vk_mcp : {
      mcp_client_name  = bifrost_mcp_client.test.name
      tools_to_execute = c.tools
    }
  ]
}

output "vk_id" {
  value = bifrost_virtual_key.test.id
}
