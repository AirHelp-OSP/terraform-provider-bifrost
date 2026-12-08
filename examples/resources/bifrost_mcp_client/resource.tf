# Streamable-HTTP MCP server authenticated with an API key header.
resource "bifrost_mcp_client" "docs" {
  name              = "docs"
  connection_type   = "http"
  connection_string = "https://mcp.example.com/mcp"

  headers = {
    "Authorization" = "Bearer ${var.docs_mcp_token}"
  }

  tools_to_execute      = ["search", "fetch"]
  tools_to_auto_execute = ["search"]
}

# MCP server started by Bifrost as a subprocess.
resource "bifrost_mcp_client" "filesystem" {
  name            = "filesystem"
  connection_type = "stdio"
  auth_type       = "none"

  stdio_config = {
    command = "npx"
    args    = ["-y", "@modelcontextprotocol/server-filesystem", "/data"]
  }

  tools_to_execute = ["*"]
}

variable "docs_mcp_token" {
  type      = string
  sensitive = true
}
