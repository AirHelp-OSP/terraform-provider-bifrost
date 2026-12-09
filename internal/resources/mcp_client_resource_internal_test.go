package resources

import (
	"encoding/json"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/maximhq/bifrost/core/schemas"
)

// A config as GET /api/mcp/clients serves it (Bifrost v2.3.0): durations as
// nanoseconds / Go duration strings and header values redacted.
const mcpClientJSON = `{
  "client_id": "c1",
  "name": "e2e_mcp",
  "endpoint_slug": "e2e_mcp",
  "is_code_mode_client": false,
  "connection_type": "http",
  "connection_string": {"value": "http://mcp:8080/mcp"},
  "auth_type": "headers",
  "headers": {
    "X-Api-Key": {"value": "e2e-************************4567"},
    "X-Extra": {"value": "abc"}
  },
  "tools_to_execute": ["echo", "add"],
  "is_ping_available": true,
  "tool_sync_interval": 600000000000,
  "tool_execution_timeout": "30s",
  "max_instructions_length": 512,
  "tool_pricing": {"echo": 0.5},
  "disabled": false,
  "allow_by_default": true
}`

func decodeMCPClient(t *testing.T) *schemas.MCPClientConfig {
	t.Helper()
	var c schemas.MCPClientConfig
	if err := json.Unmarshal([]byte(mcpClientJSON), &c); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return &c
}

func TestMCPResponseToModel(t *testing.T) {
	prior := &MCPClientResourceModel{
		Headers: map[string]types.String{"X-Api-Key": types.StringValue("e2e-secret-value-1234567")},
	}
	m := mcpResponseToModel(decodeMCPClient(t), prior)

	if got := m.ToolSyncInterval.ValueInt64(); got != 10 {
		t.Errorf("tool_sync_interval: got %d minutes, want 10", got)
	}
	if got := m.ToolExecutionTimeout.ValueInt64(); got != 30 {
		t.Errorf("tool_execution_timeout: got %d seconds, want 30", got)
	}
	if got := m.MaxInstructionsLength.ValueInt64(); got != 512 {
		t.Errorf("max_instructions_length: got %d, want 512", got)
	}
	if got := m.ConnectionString.ValueString(); got != "http://mcp:8080/mcp" {
		t.Errorf("connection_string: got %q", got)
	}
	if !m.AllowByDefault.ValueBool() || !m.IsPingAvailable.ValueBool() || m.Disabled.ValueBool() {
		t.Errorf("unexpected flags: %+v", m)
	}
	if !m.NeedsSessionStickiness.IsNull() {
		t.Errorf("needs_session_stickiness not returned by Bifrost must be null, got %v", m.NeedsSessionStickiness)
	}
	if got := m.Headers["X-Api-Key"].ValueString(); got != "e2e-secret-value-1234567" {
		t.Errorf("configured header value must be kept over the redacted one, got %q", got)
	}
	if got := m.Headers["X-Extra"].ValueString(); got != "abc" {
		t.Errorf("header added outside Terraform must show its served value, got %q", got)
	}
	if len(m.ToolsToExecute) != 2 || len(m.ToolsToAutoExecute) != 0 || m.ToolsToAutoExecute == nil {
		t.Errorf("tool lists: got %v / %#v", m.ToolsToExecute, m.ToolsToAutoExecute)
	}
	if m.AllowedExtraHeaders == nil {
		t.Error("allowed_extra_headers defaults to [] and must not be null")
	}
	if m.ToolPricing["echo"].ValueFloat64() != 0.5 {
		t.Errorf("tool_pricing: got %v", m.ToolPricing)
	}
	if m.TLSConfig != nil || m.StdioConfig != nil {
		t.Errorf("unset blocks must stay null: tls=%v stdio=%v", m.TLSConfig, m.StdioConfig)
	}
}

func TestAPIToHeaders(t *testing.T) {
	const secret = "e2e-secret-value-1234567"
	api := map[string]schemas.SecretVar{"X-Api-Key": {Val: redactSecret(secret)}}

	if got := apiToHeaders(api, map[string]types.String{"X-Api-Key": types.StringValue(secret)}); got["X-Api-Key"].ValueString() != secret {
		t.Errorf("matching redacted value must keep the configured value, got %v", got)
	}
	changed := apiToHeaders(api, map[string]types.String{"X-Api-Key": types.StringValue("another-secret-value-890")})
	if got := changed["X-Api-Key"].ValueString(); got != redactSecret(secret) {
		t.Errorf("value changed outside Terraform must surface as drift, got %q", got)
	}
	short := map[string]schemas.SecretVar{"X-Short": {Val: "*****"}}
	if got := apiToHeaders(short, map[string]types.String{"X-Short": types.StringValue("abcde")}); got["X-Short"].ValueString() != "abcde" {
		t.Errorf("short values are fully masked and must still match, got %v", got)
	}
	if got := apiToHeaders(nil, map[string]types.String{"X-Api-Key": types.StringValue(secret)}); got == nil || len(got) != 0 {
		t.Errorf("headers removed outside Terraform must yield an empty map, got %#v", got)
	}
	if got := apiToHeaders(nil, nil); got != nil {
		t.Errorf("no headers anywhere must stay null, got %#v", got)
	}
}

func TestAPIToHeaders_SecretReferenceKeepsPrior(t *testing.T) {
	var api map[string]schemas.SecretVar
	if err := json.Unmarshal([]byte(`{"Authorization": {"value": "", "ref": "env.MCP_TOKEN", "type": "env"}}`), &api); err != nil {
		t.Fatal(err)
	}
	got := apiToHeaders(api, map[string]types.String{"Authorization": types.StringValue("env.MCP_TOKEN")})
	if got["Authorization"].ValueString() != "env.MCP_TOKEN" {
		t.Errorf("env reference must be kept from prior, got %v", got)
	}
}

func TestAPIToTLSConfig(t *testing.T) {
	if got := apiToTLSConfig(&schemas.MCPTLSConfig{}, nil); got != nil {
		t.Errorf("an empty server block with no prior must stay null, got %+v", got)
	}
	prior := &MCPTLSConfigModel{InsecureSkipVerify: types.BoolValue(false), CACertPEM: types.StringValue("PEM")}
	got := apiToTLSConfig(&schemas.MCPTLSConfig{CACertPEM: &schemas.SecretVar{Val: "PEM-************************-PEM"}}, prior)
	if got == nil || got.CACertPEM.ValueString() != "PEM" {
		t.Errorf("redacted CA certificate must be kept from prior, got %+v", got)
	}
	got = apiToTLSConfig(nil, prior)
	if got == nil || !got.CACertPEM.IsNull() {
		t.Errorf("CA certificate removed outside Terraform must show as drift, got %+v", got)
	}
}

func TestMCPModelToUpdateRequest_SendsEveryManagedField(t *testing.T) {
	m := MCPClientResourceModel{
		Name:           types.StringValue("x"),
		ConnectionType: types.StringValue("http"),
	}
	body, err := json.Marshal(mcpModelToUpdateRequest(m))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{
		"headers": `{}`, "tool_pricing": `{}`, "tools_to_execute": `[]`, "tools_to_auto_execute": `[]`,
		"allowed_extra_headers": `[]`, "tls_config": `{"insecure_skip_verify":false}`,
	} {
		if string(got[k]) != want {
			t.Errorf("%s: got %s, want %s (Bifrost keeps omitted fields)", k, got[k], want)
		}
	}
	if _, ok := got["needs_session_stickiness"]; ok {
		t.Error("needs_session_stickiness must be omitted when not set: Bifrost rejects an explicit false for sse/stdio")
	}

	m.ConnectionType = types.StringValue("stdio")
	if req := mcpModelToUpdateRequest(m); req.TLSConfig != nil {
		t.Errorf("stdio clients must not get a tls_config, got %+v", req.TLSConfig)
	}
}
