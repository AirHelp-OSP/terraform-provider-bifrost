package e2e

import (
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/gruntwork-io/terratest/modules/terraform"
	test_structure "github.com/gruntwork-io/terratest/modules/test-structure"
)

type mcpClientState struct {
	ClientID       string   `json:"client_id"`
	Name           string   `json:"name"`
	ToolsToExecute []string `json:"tools_to_execute"`
	ToolsAuto      []string `json:"tools_to_auto_execute"`
	Headers        map[string]struct {
		Value string `json:"value"`
	} `json:"headers"`
}

// getMCPClient returns the MCP client with the given ID, or nil when Bifrost
// has none.
func getMCPClient(t *testing.T, id string) *mcpClientState {
	t.Helper()
	var envelope struct {
		Clients []struct {
			Config mcpClientState `json:"config"`
		} `json:"clients"`
	}
	body := bifrostGet(t, "/api/mcp/clients?server="+url.QueryEscape(id))
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("decode mcp clients: %v (body=%s)", err, string(body))
	}
	for _, c := range envelope.Clients {
		if c.Config.ClientID == id {
			return &c.Config
		}
	}
	return nil
}

func TestBifrostMCPClient(t *testing.T) {
	tfDir := test_structure.CopyTerraformFolderToTemp(t, ".", "testdata/mcp_client")

	const firstKey, secondKey = "first-secret-value-0001", "second-secret-value-0002"
	opts := modelLimitOptions(tfDir, map[string]interface{}{
		"mcp_url":     mcpServerURL,
		"client_name": "e2e_mcp",
		"api_key":     firstKey,
	})
	defer terraform.Destroy(t, opts)

	terraform.Apply(t, opts)
	id := terraform.Output(t, opts, "client_id")
	c := getMCPClient(t, id)
	if c == nil {
		t.Fatalf("MCP client %s not found after create", id)
	}
	if !slices.Equal(c.ToolsToExecute, []string{"echo"}) {
		t.Errorf("after create: tools_to_execute = %v, want [echo]", c.ToolsToExecute)
	}
	if v := c.Headers["X-Api-Key"].Value; v == firstKey || !strings.Contains(v, "*") {
		t.Errorf("expected Bifrost to serve X-Api-Key redacted, got %q", v)
	}
	if !mcpServerSawAPIKey(firstKey) {
		t.Error("MCP server never received the configured X-Api-Key")
	}
	if got := terraform.Output(t, opts, "endpoint_slug"); got == "" {
		t.Error("endpoint_slug was not read back")
	}
	assertCleanPlan(t, opts, "create (headers redacted by Bifrost)")

	opts.Vars["api_key"] = secondKey
	opts.Vars["tools"] = []string{"echo", "add"}
	opts.Vars["auto_tools"] = []string{"echo"}
	opts.Vars["tool_sync_interval"] = 10
	terraform.Apply(t, opts)
	c = getMCPClient(t, id)
	if !slices.Equal(c.ToolsToExecute, []string{"echo", "add"}) || !slices.Equal(c.ToolsAuto, []string{"echo"}) {
		t.Errorf("after update: tools_to_execute = %v, tools_to_auto_execute = %v", c.ToolsToExecute, c.ToolsAuto)
	}
	if !mcpServerSawAPIKey(secondKey) {
		t.Error("MCP server never received the updated X-Api-Key")
	}
	assertCleanPlan(t, opts, "update")

	bifrostPut(t, "/api/mcp/client/"+id, `{"headers":{"X-Api-Key":"rotated-out-of-band-0003"}}`)
	assertDriftDetected(t, opts, "header value")
	terraform.Apply(t, opts)
	assertCleanPlan(t, opts, "header drift repair")

	opts.Vars["auto_tools"] = []string{}
	opts.Vars["tools"] = []string{}
	terraform.Apply(t, opts)
	if c = getMCPClient(t, id); len(c.ToolsToExecute) != 0 {
		t.Errorf("after clearing: tools_to_execute = %v, want []", c.ToolsToExecute)
	}
	assertCleanPlan(t, opts, "clear tools")

	if _, err := terraform.RunTerraformCommandE(t, opts, "state", "rm", "bifrost_mcp_client.test"); err != nil {
		t.Fatalf("state rm failed: %v", err)
	}
	importArgs := append([]string{"import"}, terraform.FormatTerraformVarsAsArgs(opts.Vars)...)
	importArgs = append(importArgs, "bifrost_mcp_client.test", "e2e_mcp")
	if _, err := terraform.RunTerraformCommandE(t, opts, importArgs...); err != nil {
		t.Fatalf("import by name failed: %v", err)
	}
	// Imported header values are redacted, so the first apply sends the
	// configured ones again.
	terraform.Apply(t, opts)
	if got := terraform.Output(t, opts, "client_id"); got != id {
		t.Errorf("import by name resolved client %q, want %q", got, id)
	}
	assertCleanPlan(t, opts, "import")

	terraform.Destroy(t, opts)
	if c := getMCPClient(t, id); c != nil {
		t.Errorf("MCP client %s still exists after destroy", id)
	}
}

type vkMCPConfig struct {
	ToolsToExecute []string `json:"tools_to_execute"`
	MCPClient      struct {
		Name string `json:"name"`
	} `json:"mcp_client"`
}

func getVKMCPConfigs(t *testing.T, vkID string) []vkMCPConfig {
	t.Helper()
	var envelope struct {
		VirtualKey struct {
			MCPConfigs []vkMCPConfig `json:"mcp_configs"`
		} `json:"virtual_key"`
	}
	body := bifrostGet(t, "/api/governance/virtual-keys/"+vkID)
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("decode virtual key: %v (body=%s)", err, string(body))
	}
	return envelope.VirtualKey.MCPConfigs
}

func assertVKMCPTools(t *testing.T, vkID, step string, want []string) {
	t.Helper()
	got := getVKMCPConfigs(t, vkID)
	if want == nil {
		if len(got) != 0 {
			t.Errorf("%s: expected no MCP configs, got %+v", step, got)
		}
		return
	}
	if len(got) != 1 || got[0].MCPClient.Name != "e2e_vk_mcp" || !slices.Equal(got[0].ToolsToExecute, want) {
		t.Errorf("%s: expected one MCP config for e2e_vk_mcp with tools %v, got %+v", step, want, got)
	}
}

func mcpAccess(tools ...string) []map[string]interface{} {
	return []map[string]interface{}{{"tools": tools}}
}

func TestBifrostVirtualKeyMCPConfigs(t *testing.T) {
	tfDir := test_structure.CopyTerraformFolderToTemp(t, ".", "testdata/virtual_key_mcp")

	opts := modelLimitOptions(tfDir, map[string]interface{}{
		"mcp_url":     mcpServerURL,
		"vk_name":     "e2e-vk-mcp",
		"client_name": "e2e_vk_mcp",
		"vk_mcp":      mcpAccess("echo"),
	})
	defer terraform.Destroy(t, opts)

	terraform.Apply(t, opts)
	vkID := terraform.Output(t, opts, "vk_id")
	assertVKMCPTools(t, vkID, "create", []string{"echo"})
	assertCleanPlan(t, opts, "create")

	opts.Vars["vk_mcp"] = mcpAccess("*")
	terraform.Apply(t, opts)
	assertVKMCPTools(t, vkID, "change tools", []string{"*"})
	assertCleanPlan(t, opts, "change tools")

	bifrostPut(t, "/api/governance/virtual-keys/"+vkID, `{"mcp_configs":[]}`)
	assertVKMCPTools(t, vkID, "out-of-band clear", nil)
	assertDriftDetected(t, opts, "mcp_configs")
	terraform.Apply(t, opts)
	assertVKMCPTools(t, vkID, "drift repair", []string{"*"})

	if _, err := terraform.RunTerraformCommandE(t, opts, "state", "rm", "bifrost_virtual_key.test"); err != nil {
		t.Fatalf("state rm failed: %v", err)
	}
	importArgs := append([]string{"import"}, terraform.FormatTerraformVarsAsArgs(opts.Vars)...)
	importArgs = append(importArgs, "bifrost_virtual_key.test", vkID)
	if _, err := terraform.RunTerraformCommandE(t, opts, importArgs...); err != nil {
		t.Fatalf("import failed: %v", err)
	}
	assertCleanPlan(t, opts, "import")

	opts.Vars["vk_mcp"] = []map[string]interface{}{}
	terraform.Apply(t, opts)
	assertVKMCPTools(t, vkID, "mcp_configs = []", nil)
	assertCleanPlan(t, opts, "mcp_configs = []")

	// A null mcp_configs leaves access set outside Terraform alone.
	delete(opts.Vars, "vk_mcp")
	terraform.Apply(t, opts)
	bifrostPut(t, "/api/governance/virtual-keys/"+vkID, `{"mcp_configs":[{"mcp_client_name":"e2e_vk_mcp","tools_to_execute":["add"]}]}`)
	assertCleanPlan(t, opts, "unmanaged mcp_configs")
	terraform.Apply(t, opts)
	assertVKMCPTools(t, vkID, "apply with unmanaged mcp_configs", []string{"add"})
}
