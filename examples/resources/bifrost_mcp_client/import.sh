# MCP clients are imported by client ID or by name. Header values are
# returned redacted, so the first apply after import sends the configured ones.
terraform import bifrost_mcp_client.docs docs
