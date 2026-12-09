# Virtual key with budget and rate limit, balanced across two providers.
resource "bifrost_virtual_key" "team_key" {
  name             = "team-alpha-key"
  description      = "Virtual key for Team Alpha with monthly budget"
  is_active        = true
  calendar_aligned = true
  content_logging  = "disabled"

  metadata = {
    team = "alpha"
    env  = "prod"
  }

  budgets = [
    {
      max_limit      = 500.0
      reset_duration = "1M"
    },
  ]

  rate_limit = {
    request_max_limit      = 10000
    request_reset_duration = "1d"
    token_max_limit        = 5000000
    token_reset_duration   = "1d"
  }

  provider_configs = [
    {
      provider = "bedrock"
      weight   = 0.7
    },
    {
      provider = "my-openai"
      weight   = 0.3
    }
  ]

  # Authoritative when set: [] removes all MCP access. Leave it unset to
  # manage MCP access outside Terraform.
  mcp_configs = [
    {
      mcp_client_name  = bifrost_mcp_client.docs.name
      tools_to_execute = ["search"]
    },
  ]
}

output "virtual_key_value" {
  value     = bifrost_virtual_key.team_key.value
  sensitive = true
}

output "virtual_key_id" {
  value = bifrost_virtual_key.team_key.id
}
