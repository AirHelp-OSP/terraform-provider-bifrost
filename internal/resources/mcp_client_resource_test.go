package resources_test

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/airhelp-osp/terraform-provider-bifrost/internal/provider"
)

func TestAccMCPClient_ConfigValidation(t *testing.T) {
	const providerBlock = `
provider "bifrost" {
  endpoint = "http://example.invalid"
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: provider.ProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: providerBlock + `
resource "bifrost_mcp_client" "test" {
  name            = "docs"
  connection_type = "http"
}
`,
				ExpectError: regexp.MustCompile(`connection_string is required`),
			},
			{
				Config: providerBlock + `
resource "bifrost_mcp_client" "test" {
  name              = "docs"
  connection_type   = "stdio"
  connection_string = "http://mcp.invalid/mcp"
}
`,
				ExpectError: regexp.MustCompile(`(?s)stdio_config is required.*connection_string applies to http and sse`),
			},
			{
				Config: providerBlock + `
resource "bifrost_mcp_client" "test" {
  name              = "my-docs"
  connection_type   = "http"
  connection_string = "http://mcp.invalid/mcp"
}
`,
				ExpectError: regexp.MustCompile(`must be ASCII without spaces or hyphens`),
			},
			{
				Config: providerBlock + `
resource "bifrost_mcp_client" "test" {
  name                  = "docs"
  connection_type       = "http"
  connection_string     = "http://mcp.invalid/mcp"
  tools_to_auto_execute = ["search"]
}
`,
				ExpectError: regexp.MustCompile(`must be a subset of tools_to_execute`),
			},
			{
				Config: providerBlock + `
resource "bifrost_mcp_client" "test" {
  name              = "docs"
  connection_type   = "http"
  connection_string = "http://mcp.invalid/mcp"
  auth_type         = "oauth"
}
`,
				ExpectError: regexp.MustCompile(`Attribute auth_type value must be one of`),
			},
			{
				Config: providerBlock + `
resource "bifrost_mcp_client" "test" {
  name              = "docs"
  connection_type   = "http"
  connection_string = "http://mcp.invalid/mcp"
  tools_to_execute  = ["*"]
}
`,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}
