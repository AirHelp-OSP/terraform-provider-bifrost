package e2e

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/gruntwork-io/terratest/modules/terraform"
	test_structure "github.com/gruntwork-io/terratest/modules/test-structure"
)

func TestBifrostVirtualKeyResource(t *testing.T) {
	tfDir := test_structure.CopyTerraformFolderToTemp(t, ".", "testdata/virtual_key")

	opts := &terraform.Options{
		TerraformDir:             tfDir,
		TerraformBinary:          "tofu",
		RetryableTerraformErrors: bifrostRetryable,
		MaxRetries:               3,
		TimeBetweenRetries:       2 * time.Second,
		EnvVars: map[string]string{
			"TF_CLI_CONFIG_FILE": tofuRCPath,
		},
		Vars: map[string]interface{}{
			"endpoint":     bifrostEndpoint,
			"username":     bifrostUsername,
			"password":     bifrostPassword,
			"vk_name":      "e2e-vk",
			"description":  "initial",
			"budget_limit": 100,
		},
	}
	defer terraform.Destroy(t, opts)

	terraform.Apply(t, opts)

	if got := terraform.Output(t, opts, "description"); got != "initial" {
		t.Errorf("description: got %q, want %q", got, "initial")
	}
	if got := terraform.Output(t, opts, "budget_limit"); got != "100" {
		t.Errorf("budget_limit: got %q, want %q", got, "100")
	}
	vkID := terraform.Output(t, opts, "vk_id")
	if vkID == "" {
		t.Fatal("vk_id output was empty")
	}
	if val := terraform.Output(t, opts, "vk_value"); val == "" {
		t.Error("vk_value output was empty")
	}

	// Regression guard for INFRA-1069: pre-fix, the provider sent the budget
	// under the singular `budget` JSON key while Bifrost v1.5.0 expects the
	// `budgets` array, so the server silently dropped the field and the budget
	// was never persisted. Hit /api/governance/budgets directly to confirm a
	// budget really exists on the server for this VK.
	assertVKBudget(t, vkID, 100.0, "1M")

	// Update — change description and budget.
	opts.Vars["description"] = "updated"
	opts.Vars["budget_limit"] = 250
	terraform.Apply(t, opts)

	if got := terraform.Output(t, opts, "description"); got != "updated" {
		t.Errorf("after update, description: got %q, want %q", got, "updated")
	}
	if got := terraform.Output(t, opts, "budget_limit"); got != "250" {
		t.Errorf("after update, budget_limit: got %q, want %q", got, "250")
	}
	assertVKBudget(t, vkID, 250.0, "1M")

	exitCode := terraform.PlanExitCode(t, opts)
	if exitCode != 0 {
		t.Errorf("plan after apply: expected no changes (exit 0), got exit %d", exitCode)
	}
}

// bifrostBudget is the subset of a virtual key's embedded budget we assert on.
type bifrostBudget struct {
	ID            string  `json:"id"`
	MaxLimit      float64 `json:"max_limit"`
	ResetDuration string  `json:"reset_duration"`
}

// getVKBudgets fetches a virtual key from the running Bifrost container and
// returns its embedded budgets.
//
// Note: as of Bifrost v1.6.x a VK-scoped budget is stored under a
// model_config_id rather than a virtual_key_id, so it is no longer discoverable
// by filtering the global /api/governance/budgets list on virtual_key_id. The
// VK detail endpoint, which embeds the budget directly, is the canonical source.
func getVKBudgets(t *testing.T, vkID string) []bifrostBudget {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, bifrostEndpoint+"/api/governance/virtual-keys/"+vkID, nil)
	if err != nil {
		t.Fatalf("build virtual-key request: %v", err)
	}
	req.SetBasicAuth(bifrostUsername, bifrostPassword)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /api/governance/virtual-keys/%s: %v", vkID, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/governance/virtual-keys/%s: status %d, body %s", vkID, resp.StatusCode, string(body))
	}
	var envelope struct {
		VirtualKey struct {
			Budgets []bifrostBudget `json:"budgets"`
		} `json:"virtual_key"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("decode virtual key: %v (body=%s)", err, string(body))
	}
	return envelope.VirtualKey.Budgets
}

// assertVKBudget fails the test unless the virtual key has exactly one embedded
// budget with the expected max_limit and reset_duration.
func assertVKBudget(t *testing.T, vkID string, wantMax float64, wantReset string) {
	t.Helper()
	budgets := getVKBudgets(t, vkID)
	if len(budgets) != 1 {
		t.Fatalf("expected 1 budget for vk %s, got %d: %+v", vkID, len(budgets), budgets)
	}
	got := budgets[0]
	if got.MaxLimit != wantMax {
		t.Errorf("budget.max_limit for vk %s: got %v, want %v", vkID, got.MaxLimit, wantMax)
	}
	if got.ResetDuration != wantReset {
		t.Errorf("budget.reset_duration for vk %s: got %q, want %q", vkID, got.ResetDuration, wantReset)
	}
}

// TestBifrostVirtualKeyCalendarAligned guards that calendar alignment reaches
// Bifrost. It used to be set per budget, which Bifrost's HTTP API ignores, while
// the provider kept the configured value in state so the plan stayed clean.
func TestBifrostVirtualKeyCalendarAligned(t *testing.T) {
	tfDir := test_structure.CopyTerraformFolderToTemp(t, ".", "testdata/virtual_key")

	opts := modelLimitOptions(tfDir, map[string]interface{}{
		"vk_name":          "e2e-vk-calendar",
		"calendar_aligned": true,
	})
	defer terraform.Destroy(t, opts)

	terraform.Apply(t, opts)
	vkID := terraform.Output(t, opts, "vk_id")
	if !getVKCalendarAligned(t, vkID) {
		t.Error("after create: calendar_aligned not set on the server")
	}
	assertCleanPlan(t, opts, "create")

	bifrostPut(t, "/api/governance/virtual-keys/"+vkID, `{"calendar_aligned":false}`)
	assertDriftDetected(t, opts, "calendar_aligned")
	terraform.Apply(t, opts)
	if !getVKCalendarAligned(t, vkID) {
		t.Error("drift repair did not restore calendar_aligned")
	}

	opts.Vars["calendar_aligned"] = false
	terraform.Apply(t, opts)
	if getVKCalendarAligned(t, vkID) {
		t.Error("after disabling: calendar_aligned still set on the server")
	}
	assertCleanPlan(t, opts, "disable")
}

func getVKCalendarAligned(t *testing.T, vkID string) bool {
	t.Helper()
	var envelope struct {
		VirtualKey struct {
			CalendarAligned bool `json:"calendar_aligned"`
		} `json:"virtual_key"`
	}
	body := bifrostGet(t, "/api/governance/virtual-keys/"+vkID)
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("decode virtual key: %v (body=%s)", err, string(body))
	}
	return envelope.VirtualKey.CalendarAligned
}

func TestBifrostVirtualKeyContentLogging(t *testing.T) {
	tfDir := test_structure.CopyTerraformFolderToTemp(t, ".", "testdata/virtual_key")

	opts := modelLimitOptions(tfDir, map[string]interface{}{
		"vk_name":         "e2e-vk-content-logging",
		"content_logging": "disabled",
	})
	defer terraform.Destroy(t, opts)

	terraform.Apply(t, opts)
	vkID := terraform.Output(t, opts, "vk_id")
	assertVKDisableContentLogging(t, vkID, "create", new(true))
	assertCleanPlan(t, opts, "create")

	bifrostPut(t, "/api/governance/virtual-keys/"+vkID, `{"disable_content_logging":false}`)
	assertDriftDetected(t, opts, "disable_content_logging")
	terraform.Apply(t, opts)
	assertVKDisableContentLogging(t, vkID, "drift repair", new(true))

	opts.Vars["content_logging"] = "enabled"
	terraform.Apply(t, opts)
	assertVKDisableContentLogging(t, vkID, "enable", new(false))
	assertCleanPlan(t, opts, "enable")

	delete(opts.Vars, "content_logging")
	terraform.Apply(t, opts)
	assertVKDisableContentLogging(t, vkID, "inherit", nil)
	assertCleanPlan(t, opts, "inherit")

	opts.Vars["content_logging"] = "disabled"
	terraform.Apply(t, opts)
	if _, err := terraform.RunTerraformCommandE(t, opts, "state", "rm", "bifrost_virtual_key.test"); err != nil {
		t.Fatalf("state rm failed: %v", err)
	}
	importArgs := append([]string{"import"}, terraform.FormatTerraformVarsAsArgs(opts.Vars)...)
	importArgs = append(importArgs, "bifrost_virtual_key.test", vkID)
	if _, err := terraform.RunTerraformCommandE(t, opts, importArgs...); err != nil {
		t.Fatalf("import failed: %v", err)
	}
	assertCleanPlan(t, opts, "import")
}

func assertVKDisableContentLogging(t *testing.T, vkID, step string, want *bool) {
	t.Helper()
	var envelope struct {
		VirtualKey struct {
			DisableContentLogging *bool `json:"disable_content_logging"`
		} `json:"virtual_key"`
	}
	body := bifrostGet(t, "/api/governance/virtual-keys/"+vkID)
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("decode virtual key: %v (body=%s)", err, string(body))
	}
	got := envelope.VirtualKey.DisableContentLogging
	if (got == nil) != (want == nil) || (got != nil && *got != *want) {
		t.Errorf("after %s: disable_content_logging = %s, want %s", step, fmtBoolPtr(got), fmtBoolPtr(want))
	}
}

func fmtBoolPtr(v *bool) string {
	if v == nil {
		return "null"
	}
	return fmt.Sprint(*v)
}

// TestBifrostVirtualKeyKeyIDs guards that key_ids are read back from Bifrost.
// They used to be copied from prior state, so keys unassigned outside
// Terraform never showed up as drift.
func TestBifrostVirtualKeyKeyIDs(t *testing.T) {
	tfDir := test_structure.CopyTerraformFolderToTemp(t, ".", "testdata/virtual_key_keys")

	opts := modelLimitOptions(tfDir, map[string]interface{}{})
	defer terraform.Destroy(t, opts)

	terraform.Apply(t, opts)
	vkID := terraform.Output(t, opts, "vk_id")
	if got := len(getVKProviderConfigKeys(t, vkID)); got != 2 {
		t.Errorf("after create: expected 2 keys on the provider config, got %d", got)
	}
	assertCleanPlan(t, opts, "create")

	providerName := terraform.Output(t, opts, "provider_name")
	bifrostPut(t, "/api/governance/virtual-keys/"+vkID, fmt.Sprintf(
		`{"provider_configs":[{"provider":%q,"allowed_models":["*"],"key_ids":[%q]}]}`,
		providerName, terraform.Output(t, opts, "first_key_id")))
	if got := len(getVKProviderConfigKeys(t, vkID)); got != 1 {
		t.Fatalf("out-of-band change did not unassign a key, %d keys left", got)
	}
	assertDriftDetected(t, opts, "key_ids")
	terraform.Apply(t, opts)
	if got := len(getVKProviderConfigKeys(t, vkID)); got != 2 {
		t.Errorf("drift repair did not restore both keys, got %d", got)
	}
	assertCleanPlan(t, opts, "key_ids drift repair")

	opts.Vars["key_names"] = []string{"*"}
	terraform.Apply(t, opts)
	assertCleanPlan(t, opts, "key_ids = [\"*\"]")
}

func getVKProviderConfigKeys(t *testing.T, vkID string) []string {
	t.Helper()
	var envelope struct {
		VirtualKey struct {
			ProviderConfigs []struct {
				Keys []struct {
					KeyID string `json:"key_id"`
				} `json:"keys"`
			} `json:"provider_configs"`
		} `json:"virtual_key"`
	}
	body := bifrostGet(t, "/api/governance/virtual-keys/"+vkID)
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("decode virtual key: %v (body=%s)", err, string(body))
	}
	if len(envelope.VirtualKey.ProviderConfigs) != 1 {
		t.Fatalf("expected 1 provider config, got %d (body=%s)", len(envelope.VirtualKey.ProviderConfigs), string(body))
	}
	var ids []string
	for _, k := range envelope.VirtualKey.ProviderConfigs[0].Keys {
		ids = append(ids, k.KeyID)
	}
	return ids
}

// TestBifrostVirtualKeyMetadata covers metadata (Bifrost v2.4.0+): set,
// changed outside Terraform, updated, and removed.
func TestBifrostVirtualKeyMetadata(t *testing.T) {
	requireBifrost(t, "v2.4.0")
	tfDir := test_structure.CopyTerraformFolderToTemp(t, ".", "testdata/virtual_key")

	opts := modelLimitOptions(tfDir, map[string]interface{}{
		"vk_name":  "e2e-vk-metadata",
		"metadata": map[string]string{"team": "ml", "env": "e2e"},
	})
	defer terraform.Destroy(t, opts)

	terraform.Apply(t, opts)
	vkID := terraform.Output(t, opts, "vk_id")
	if got := getVKMetadata(t, vkID); len(got) != 2 || got["team"] != "ml" || got["env"] != "e2e" {
		t.Errorf("after create: metadata = %v", got)
	}
	assertCleanPlan(t, opts, "create")

	bifrostPut(t, "/api/governance/virtual-keys/"+vkID, `{"metadata":{"team":"other"}}`)
	assertDriftDetected(t, opts, "metadata")

	opts.Vars["metadata"] = map[string]string{"team": "platform"}
	terraform.Apply(t, opts)
	if got := getVKMetadata(t, vkID); len(got) != 1 || got["team"] != "platform" {
		t.Errorf("after update: metadata = %v", got)
	}
	assertCleanPlan(t, opts, "update")

	opts.Vars["metadata"] = nil
	terraform.Apply(t, opts)
	if got := getVKMetadata(t, vkID); len(got) != 0 {
		t.Errorf("after removal: metadata = %v, want none", got)
	}
	assertCleanPlan(t, opts, "removal")
}

func getVKMetadata(t *testing.T, vkID string) map[string]string {
	t.Helper()
	var envelope struct {
		VirtualKey struct {
			Metadata map[string]string `json:"metadata"`
		} `json:"virtual_key"`
	}
	body := bifrostGet(t, "/api/governance/virtual-keys/"+vkID)
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("decode virtual key: %v (body=%s)", err, string(body))
	}
	return envelope.VirtualKey.Metadata
}
