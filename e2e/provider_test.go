package e2e

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/gruntwork-io/terratest/modules/terraform"
	test_structure "github.com/gruntwork-io/terratest/modules/test-structure"
)

// Bifrost's embedded SQLite occasionally returns "database is locked" when two
// writes land back-to-back. We retry those.
var bifrostRetryable = map[string]string{
	".*database is locked.*": "Bifrost SQLite transient lock",
}

func TestBifrostProviderResource(t *testing.T) {
	tfDir := test_structure.CopyTerraformFolderToTemp(t, ".", "testdata/provider")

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
			"endpoint":        bifrostEndpoint,
			"username":        bifrostUsername,
			"password":        bifrostPassword,
			"provider_name":   "openai-e2e",
			"timeout_seconds": 30,
		},
	}
	defer terraform.Destroy(t, opts)

	// dev_overrides forbids `tofu init`; go straight to apply.
	terraform.Apply(t, opts)

	if got := terraform.Output(t, opts, "provider_name"); got != "openai-e2e" {
		t.Errorf("provider_name: got %q, want %q", got, "openai-e2e")
	}
	if got := terraform.Output(t, opts, "timeout_seconds"); got != "30" {
		t.Errorf("timeout_seconds: got %q, want %q", got, "30")
	}

	// Verify idempotence: re-plan with the same config produces no changes.
	if exitCode := terraform.PlanExitCode(t, opts); exitCode != 0 {
		t.Errorf("plan after apply: expected no changes (exit 0), got exit %d", exitCode)
	}
}

func privateNetworkOpts(t *testing.T, providerName string, allowPrivateNetwork bool) *terraform.Options {
	return &terraform.Options{
		TerraformDir:             test_structure.CopyTerraformFolderToTemp(t, ".", "testdata/provider_private_network"),
		TerraformBinary:          "tofu",
		RetryableTerraformErrors: bifrostRetryable,
		MaxRetries:               3,
		TimeBetweenRetries:       2 * time.Second,
		EnvVars: map[string]string{
			"TF_CLI_CONFIG_FILE": tofuRCPath,
		},
		Vars: map[string]interface{}{
			"endpoint":              bifrostEndpoint,
			"username":              bifrostUsername,
			"password":              bifrostPassword,
			"provider_name":         providerName,
			"allow_private_network": allowPrivateNetwork,
		},
	}
}

func TestBifrostProviderResource_AllowPrivateNetwork(t *testing.T) {
	opts := privateNetworkOpts(t, "openai-private-e2e", true)
	defer terraform.Destroy(t, opts)

	terraform.Apply(t, opts)

	if got := terraform.Output(t, opts, "allow_private_network"); got != "true" {
		t.Errorf("allow_private_network: got %q, want %q", got, "true")
	}
	if exitCode := terraform.PlanExitCode(t, opts); exitCode != 0 {
		t.Errorf("plan after apply: expected no changes (exit 0), got exit %d", exitCode)
	}
}

func TestBifrostProviderResource_AllowPrivateNetwork_Enforced(t *testing.T) {
	opts := privateNetworkOpts(t, "openai-private-denied-e2e", false)
	defer terraform.Destroy(t, opts)

	_, err := terraform.ApplyE(t, opts)
	if err == nil {
		t.Fatal("apply with a private base URL and allow_private_network=false must fail")
	}
	// tofu wraps long diagnostics across lines, so match a stable prefix only.
	if !strings.Contains(err.Error(), "Error creating provider") || !strings.Contains(err.Error(), "private IP addresses are not") {
		t.Errorf("expected the SSRF rejection in the error, got: %v", err)
	}
}

// Bifrost replaces network_config wholesale on PUT, so an omitted (false) flag
// must re-trigger its SSRF check.
func TestBifrostProviderResource_AllowPrivateNetwork_Update(t *testing.T) {
	opts := privateNetworkOpts(t, "openai-private-update-e2e", true)
	defer terraform.Destroy(t, opts)

	if _, err := terraform.ApplyE(t, opts); err != nil {
		t.Fatalf("apply with allow_private_network=true must succeed: %v", err)
	}

	opts.Vars["allow_private_network"] = false
	_, err := terraform.ApplyE(t, opts)
	if err == nil {
		t.Fatal("flipping allow_private_network off for a private base URL must fail")
	}
	if !strings.Contains(err.Error(), "private IP addresses are not") {
		t.Errorf("expected the SSRF rejection in the update error, got: %v", err)
	}
}

// TestBifrostProviderExtraHeaders guards against perpetual diffs on
// network_config.extra_headers: Bifrost v2.4.0+ returns literal header values
// as "<REDACTED>" and only env references as written. Earlier versions return
// them as written, which must plan cleanly too.
func TestBifrostProviderExtraHeaders(t *testing.T) {
	tfDir := test_structure.CopyTerraformFolderToTemp(t, ".", "testdata/provider")

	const providerName = "openai-headers-e2e"
	opts := modelLimitOptions(tfDir, map[string]interface{}{
		"provider_name": providerName,
		"extra_headers": map[string]string{"X-Team": "platform", "X-Home": "env.HOME"},
	})
	defer terraform.Destroy(t, opts)

	terraform.Apply(t, opts)
	headers := getProviderExtraHeaders(t, providerName)
	if masked := headers["X-Team"] != "platform"; masked != bifrostAtLeast("v2.4.0") {
		t.Errorf("X-Team masked = %v, want masking only on Bifrost v2.4.0+ (got %q)", masked, headers["X-Team"])
	}
	if headers["X-Home"] != "env.HOME" {
		t.Errorf("X-Home: got %q, want the env reference back", headers["X-Home"])
	}
	assertCleanPlan(t, opts, "create with extra_headers")

	opts.Vars["extra_headers"] = map[string]string{"X-Team": "data", "X-New": "1"}
	terraform.Apply(t, opts)
	if headers := getProviderExtraHeaders(t, providerName); len(headers) != 2 || headers["X-Home"] != "" || headers["X-New"] == "" {
		t.Errorf("after update: got headers %v, want X-Team and X-New", headers)
	}
	assertCleanPlan(t, opts, "update extra_headers")

	opts.Vars["extra_headers"] = nil
	terraform.Apply(t, opts)
	if headers := getProviderExtraHeaders(t, providerName); len(headers) != 0 {
		t.Errorf("after removal: got headers %v, want none", headers)
	}
	assertCleanPlan(t, opts, "remove extra_headers")
}

func getProviderExtraHeaders(t *testing.T, name string) map[string]string {
	t.Helper()
	var p struct {
		NetworkConfig struct {
			ExtraHeaders map[string]string `json:"extra_headers"`
		} `json:"network_config"`
	}
	body := bifrostGet(t, "/api/providers/"+name)
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatalf("decode provider: %v (body=%s)", err, string(body))
	}
	return p.NetworkConfig.ExtraHeaders
}

// TestBifrostProviderResource_Import exercises the full import lifecycle:
// create → drop from state → import → apply-must-succeed → idempotent re-plan.
//
// The regression this guards: pre-fix, responseToModel suppressed `network_config`
// and `concurrency_and_buffer_size` on the post-import Read because prior.<block>
// was nil. Terraform then planned an Update that 500'd server-side with
// "a record with this name already exists" (the user-reported error).
//
// We do NOT assert zero diff immediately after import. Bifrost redacts the API
// key value on GET, so any required-secret field will legitimately show as a
// diff between post-import state (null) and the user-supplied config — the
// first post-import apply is where the secret is sent. Asserting zero diff
// after the post-import apply (idempotence) is the appropriate check.
func TestBifrostProviderResource_Import(t *testing.T) {
	tfDir := test_structure.CopyTerraformFolderToTemp(t, ".", "testdata/provider")

	// Distinct provider_name from TestBifrostProviderResource so both can run
	// against the same Bifrost container without colliding on the unique name.
	const providerName = "openai-import-e2e"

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
			"endpoint":        bifrostEndpoint,
			"username":        bifrostUsername,
			"password":        bifrostPassword,
			"provider_name":   providerName,
			"timeout_seconds": 45,
		},
	}
	defer terraform.Destroy(t, opts)

	// Create the resource so we have something to import back later.
	terraform.Apply(t, opts)

	// Drop it from state without touching the remote — simulates a lost or
	// fresh workspace adopting a pre-existing Bifrost provider.
	if _, err := terraform.RunTerraformCommandE(t, opts, "state", "rm", "bifrost_provider.test"); err != nil {
		t.Fatalf("state rm failed: %v", err)
	}

	// Re-attach via import. RunTerraformCommandE does not auto-inject -var
	// from opts.Vars the way Apply/Destroy do, so format them explicitly —
	// import needs to evaluate the config to resolve the resource address.
	importArgs := append([]string{"import"}, terraform.FormatTerraformVarsAsArgs(opts.Vars)...)
	importArgs = append(importArgs, "bifrost_provider.test", providerName)
	if _, err := terraform.RunTerraformCommandE(t, opts, importArgs...); err != nil {
		t.Fatalf("import failed: %v", err)
	}

	// The regression guard: apply after import must succeed. Pre-fix, state was
	// missing nested blocks, so Terraform planned a full Update that the Bifrost
	// server rejected with "a record with this name already exists".
	terraform.Apply(t, opts)

	// Idempotence: re-plan after the post-import apply must show no changes.
	// This proves all fields (including secrets sent on the first apply) round-trip
	// cleanly through state.
	if exitCode := terraform.PlanExitCode(t, opts); exitCode != 0 {
		t.Errorf("plan after post-import apply: expected no changes (exit 0), got exit %d", exitCode)
	}
}
