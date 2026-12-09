// Package client provides an HTTP client for the Bifrost REST API.
package client

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/maximhq/bifrost/core/schemas"
)

// maxResponseBytes caps the response body we buffer from Bifrost to avoid OOM
// on a misbehaving server.
const maxResponseBytes = 10 * 1024 * 1024

// defaultHTTPTimeout is applied when the caller does not supply a custom client.
const defaultHTTPTimeout = 30 * time.Second

// BifrostClient is an authenticated HTTP client for the Bifrost API.
type BifrostClient struct {
	BaseURL  string
	Username string
	Password string
	// Token is a Bifrost admin API key (bfak_...). When set it is sent as a
	// Bearer token and takes precedence over Username/Password.
	Token      string
	HTTPClient *http.Client
}

// New creates a new BifrostClient with a sensible default HTTP timeout.
func New(baseURL, username, password string) *BifrostClient {
	return &BifrostClient{
		BaseURL:    baseURL,
		Username:   username,
		Password:   password,
		HTTPClient: &http.Client{Timeout: defaultHTTPTimeout},
	}
}

// APIError represents an error response from the Bifrost API.
type APIError struct {
	StatusCode int
	Body       string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("bifrost API error %d: %s", e.StatusCode, e.Body)
}

// doRequest performs an authenticated HTTP request and decodes the JSON response into result.
// result may be nil if no response body is expected.
func (c *BifrostClient) doRequest(ctx context.Context, method, path string, body interface{}, result interface{}) error {
	var bodyReader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal request body: %w", err)
		}
		bodyReader = bytes.NewReader(data)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, bodyReader)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}

	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")

	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	} else if c.Username != "" || c.Password != "" {
		creds := base64.StdEncoding.EncodeToString([]byte(c.Username + ":" + c.Password))
		req.Header.Set("Authorization", "Basic "+creds)
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("execute request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("read response body: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &APIError{StatusCode: resp.StatusCode, Body: string(respBody)}
	}

	if result != nil && len(respBody) > 0 {
		if err := json.Unmarshal(respBody, result); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
	}

	return nil
}

// IsNotFound returns true if err is a 404 API error.
func IsNotFound(err error) bool {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode == http.StatusNotFound
	}
	return false
}

// IsConflict returns true if err is a 409 API error.
func IsConflict(err error) bool {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode == http.StatusConflict
	}
	return false
}

// IsAlreadyExists reports whether err is a Bifrost name-collision rejection:
// a 409 (v2.x), or a 500 whose body says "already exists" (v1.x). A name
// collision means the record exists server-side but isn't tracked in
// Terraform state, which the caller turns into import guidance.
func IsAlreadyExists(err error) bool {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode == http.StatusConflict ||
			strings.Contains(strings.ToLower(apiErr.Body), "already exists")
	}
	return false
}

// ─── Provider API types ───────────────────────────────────────────────────────

// CreateProviderRequest is the payload for POST /api/providers.
//
// As of Bifrost v1.5.0 keys are managed via the dedicated per-key endpoints
// (/api/providers/{provider}/keys); the embedded `keys` array was removed
// from the provider create/update payload.
type CreateProviderRequest struct {
	Provider                 schemas.ModelProvider             `json:"provider"`
	NetworkConfig            *schemas.NetworkConfig            `json:"network_config,omitempty"`
	ConcurrencyAndBufferSize *schemas.ConcurrencyAndBufferSize `json:"concurrency_and_buffer_size,omitempty"`
	ProxyConfig              *schemas.ProxyConfig              `json:"proxy_config,omitempty"`
	SendBackRawRequest       *bool                             `json:"send_back_raw_request,omitempty"`
	SendBackRawResponse      *bool                             `json:"send_back_raw_response,omitempty"`
	CustomProviderConfig     *schemas.CustomProviderConfig     `json:"custom_provider_config,omitempty"`
}

// UpdateProviderRequest is the payload for PUT /api/providers/{name}.
//
// Keys are not part of this payload in v1.5.0+ — manage them via
// bifrost_provider_key.
//
// proxy_config and custom_provider_config intentionally lack omitempty: since
// v2.x Bifrost keeps an omitted block as stored and only clears it on an
// explicit null, so a removed block must be sent as null to be cleared.
type UpdateProviderRequest struct {
	NetworkConfig            *schemas.NetworkConfig            `json:"network_config,omitempty"`
	ConcurrencyAndBufferSize *schemas.ConcurrencyAndBufferSize `json:"concurrency_and_buffer_size,omitempty"`
	ProxyConfig              *schemas.ProxyConfig              `json:"proxy_config"`
	SendBackRawRequest       *bool                             `json:"send_back_raw_request,omitempty"`
	SendBackRawResponse      *bool                             `json:"send_back_raw_response,omitempty"`
	CustomProviderConfig     *schemas.CustomProviderConfig     `json:"custom_provider_config"`
}

// ProviderResponse mirrors handlers.ProviderResponse.
//
// The server may still include `keys` in this response for compatibility, but
// this resource ignores them — bifrost_provider_key is the source of truth.
type ProviderResponse struct {
	Name                     schemas.ModelProvider            `json:"name"`
	NetworkConfig            schemas.NetworkConfig            `json:"network_config"`
	ConcurrencyAndBufferSize schemas.ConcurrencyAndBufferSize `json:"concurrency_and_buffer_size"`
	ProxyConfig              *schemas.ProxyConfig             `json:"proxy_config"`
	SendBackRawRequest       bool                             `json:"send_back_raw_request"`
	SendBackRawResponse      bool                             `json:"send_back_raw_response"`
	CustomProviderConfig     *schemas.CustomProviderConfig    `json:"custom_provider_config,omitempty"`
	ProviderStatus           string                           `json:"provider_status"`
}

// listProviderKeysResponse wraps the GET /api/providers/{provider}/keys body.
type listProviderKeysResponse struct {
	Keys  []schemas.Key `json:"keys"`
	Total int           `json:"total"`
}

// CreateProvider calls POST /api/providers.
func (c *BifrostClient) CreateProvider(ctx context.Context, req CreateProviderRequest) (*ProviderResponse, error) {
	var resp ProviderResponse
	if err := c.doRequest(ctx, http.MethodPost, "/api/providers", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// GetProvider calls GET /api/providers/{name}.
func (c *BifrostClient) GetProvider(ctx context.Context, name string) (*ProviderResponse, error) {
	var resp ProviderResponse
	if err := c.doRequest(ctx, http.MethodGet, "/api/providers/"+url.PathEscape(name), nil, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// UpdateProvider calls PUT /api/providers/{name}.
func (c *BifrostClient) UpdateProvider(ctx context.Context, name string, req UpdateProviderRequest) (*ProviderResponse, error) {
	var resp ProviderResponse
	if err := c.doRequest(ctx, http.MethodPut, "/api/providers/"+url.PathEscape(name), req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// DeleteProvider calls DELETE /api/providers/{name}.
func (c *BifrostClient) DeleteProvider(ctx context.Context, name string) error {
	return c.doRequest(ctx, http.MethodDelete, "/api/providers/"+url.PathEscape(name), nil, nil)
}

// ─── Provider key API ─────────────────────────────────────────────────────────
//
// Bifrost v1.5.0 exposes a dedicated per-key API under /api/providers/{provider}/keys.
// Single-key endpoints (Create/Get/Update/Delete) take and return a flat
// schemas.Key body. The list endpoint is the only one with an envelope —
// GET .../keys returns `{"keys": [...], "total": N}` (modeled as
// listProviderKeysResponse).

// CreateProviderKey calls POST /api/providers/{provider}/keys.
// Send key.ID empty; Bifrost assigns a UUID and returns it in the response.
func (c *BifrostClient) CreateProviderKey(ctx context.Context, providerName string, key schemas.Key) (*schemas.Key, error) {
	var resp schemas.Key
	path := "/api/providers/" + url.PathEscape(providerName) + "/keys"
	if err := c.doRequest(ctx, http.MethodPost, path, key, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// GetProviderKey calls GET /api/providers/{provider}/keys/{key_id}.
func (c *BifrostClient) GetProviderKey(ctx context.Context, providerName, keyID string) (*schemas.Key, error) {
	var resp schemas.Key
	path := "/api/providers/" + url.PathEscape(providerName) + "/keys/" + url.PathEscape(keyID)
	if err := c.doRequest(ctx, http.MethodGet, path, nil, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// ListProviderKeys calls GET /api/providers/{provider}/keys.
// Used during import to resolve a key name to its server-assigned id.
func (c *BifrostClient) ListProviderKeys(ctx context.Context, providerName string) ([]schemas.Key, error) {
	var resp listProviderKeysResponse
	path := "/api/providers/" + url.PathEscape(providerName) + "/keys"
	if err := c.doRequest(ctx, http.MethodGet, path, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Keys, nil
}

// updateProviderKeyRequest shadows the omitempty fields of schemas.Key that the
// provider manages. Since v2.x Bifrost applies key updates as a patch — an
// omitted field keeps its stored value — so a removed block must be sent as an
// explicit null to be cleared.
type updateProviderKeyRequest struct {
	schemas.Key
	Aliases             schemas.KeyAliases           `json:"aliases"`
	BedrockKeyConfig    *schemas.BedrockKeyConfig    `json:"bedrock_key_config"`
	CloudflareKeyConfig *schemas.CloudflareKeyConfig `json:"cloudflare_key_config"`
}

// UpdateProviderKey calls PUT /api/providers/{provider}/keys/{key_id}.
func (c *BifrostClient) UpdateProviderKey(ctx context.Context, providerName, keyID string, key schemas.Key) (*schemas.Key, error) {
	var resp schemas.Key
	path := "/api/providers/" + url.PathEscape(providerName) + "/keys/" + url.PathEscape(keyID)
	body := updateProviderKeyRequest{
		Key:                 key,
		Aliases:             key.Aliases,
		BedrockKeyConfig:    key.BedrockKeyConfig,
		CloudflareKeyConfig: key.CloudflareKeyConfig,
	}
	if err := c.doRequest(ctx, http.MethodPut, path, body, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// DeleteProviderKey calls DELETE /api/providers/{provider}/keys/{key_id}.
// The server returns the deleted Key; we discard it.
func (c *BifrostClient) DeleteProviderKey(ctx context.Context, providerName, keyID string) error {
	path := "/api/providers/" + url.PathEscape(providerName) + "/keys/" + url.PathEscape(keyID)
	return c.doRequest(ctx, http.MethodDelete, path, nil, nil)
}

// ─── Virtual Key API types ────────────────────────────────────────────────────

// VKBudget is a single budget entry, used in create/update requests and read responses.
//
// Bifrost v1.5.0 introduced multi-budget: each budget is a distinct entry keyed by
// reset_duration. The same shape works for both create and update; updates are a full
// replacement that the server reconciles by reset_duration (preserving current_usage
// for matched entries).
//
// Calendar alignment is not a budget property: Bifrost's HTTP API ignores a
// per-budget calendar_aligned and applies the owning virtual key's setting.
type VKBudget struct {
	MaxLimit      float64 `json:"max_limit"`
	ResetDuration string  `json:"reset_duration"`
}

// VKRateLimit is the rate limit shape used in create requests and API responses.
type VKRateLimit struct {
	TokenMaxLimit        *int64  `json:"token_max_limit,omitempty"`
	TokenResetDuration   *string `json:"token_reset_duration,omitempty"`
	RequestMaxLimit      *int64  `json:"request_max_limit,omitempty"`
	RequestResetDuration *string `json:"request_reset_duration,omitempty"`
}

// VKProviderConfigCreate is a provider config entry in a create or update request.
type VKProviderConfigCreate struct {
	Provider      string       `json:"provider"`
	Weight        float64      `json:"weight,omitempty"`
	AllowedModels []string     `json:"allowed_models,omitempty"`
	KeyIDs        []string     `json:"key_ids,omitempty"`
	Budgets       []VKBudget   `json:"budgets,omitempty"`
	RateLimit     *VKRateLimit `json:"rate_limit,omitempty"`
}

// VKProviderConfigResponse is a provider config entry in an API response.
// Requested key_ids come back as Keys, or as AllowAllKeys for ["*"].
type VKProviderConfigResponse struct {
	ID            uint                  `json:"id"`
	Provider      string                `json:"provider"`
	Weight        *float64              `json:"weight"`
	AllowedModels []string              `json:"allowed_models"`
	AllowAllKeys  bool                  `json:"allow_all_keys"`
	Keys          []VKProviderConfigKey `json:"keys"`
	Budgets       []VKBudget            `json:"budgets,omitempty"`
	RateLimit     *VKRateLimit          `json:"rate_limit,omitempty"`
}

// VKProviderConfigKey is a provider key associated with a VK provider config.
type VKProviderConfigKey struct {
	KeyID string `json:"key_id"`
}

// VKMCPConfig is an MCP client a virtual key may use, and which of its tools.
// ID is set on update for an entry that already exists: Bifrost allows one
// entry per client and keys existing entries by ID.
type VKMCPConfig struct {
	ID             *uint    `json:"id,omitempty"`
	MCPClientName  string   `json:"mcp_client_name"`
	ToolsToExecute []string `json:"tools_to_execute"`
}

// VKMCPConfigResponse is an MCP config entry in a virtual key response.
type VKMCPConfigResponse struct {
	ID             uint     `json:"id"`
	ToolsToExecute []string `json:"tools_to_execute"`
	MCPClient      struct {
		Name string `json:"name"`
	} `json:"mcp_client"`
}

// VirtualKeyResponse mirrors the TableVirtualKey JSON structure returned by Bifrost.
type VirtualKeyResponse struct {
	ID                    string                     `json:"id"`
	Name                  string                     `json:"name"`
	Description           string                     `json:"description,omitempty"`
	Value                 string                     `json:"value"`
	IsActive              bool                       `json:"is_active"`
	ProviderConfigs       []VKProviderConfigResponse `json:"provider_configs"`
	MCPConfigs            []VKMCPConfigResponse      `json:"mcp_configs"`
	TeamID                *string                    `json:"team_id,omitempty"`
	CustomerID            *string                    `json:"customer_id,omitempty"`
	Budgets               []VKBudget                 `json:"budgets,omitempty"`
	RateLimit             *VKRateLimit               `json:"rate_limit,omitempty"`
	CalendarAligned       bool                       `json:"calendar_aligned"`
	DisableContentLogging *bool                      `json:"disable_content_logging,omitempty"`
	Metadata              map[string]string          `json:"metadata,omitempty"`
}

// createVKResponse wraps the create VK API response envelope.
type createVKResponse struct {
	VirtualKey VirtualKeyResponse `json:"virtual_key"`
}

// getVKResponse wraps the get VK API response envelope.
type getVKResponse struct {
	VirtualKey VirtualKeyResponse `json:"virtual_key"`
}

// CreateVirtualKeyRequest is the payload for POST /api/governance/virtual-keys.
type CreateVirtualKeyRequest struct {
	Name                  string                   `json:"name"`
	Description           string                   `json:"description,omitempty"`
	ProviderConfigs       []VKProviderConfigCreate `json:"provider_configs,omitempty"`
	MCPConfigs            []VKMCPConfig            `json:"mcp_configs,omitempty"`
	TeamID                *string                  `json:"team_id,omitempty"`
	CustomerID            *string                  `json:"customer_id,omitempty"`
	Budgets               []VKBudget               `json:"budgets,omitempty"`
	RateLimit             *VKRateLimit             `json:"rate_limit,omitempty"`
	IsActive              *bool                    `json:"is_active,omitempty"`
	CalendarAligned       bool                     `json:"calendar_aligned,omitempty"`
	DisableContentLogging *bool                    `json:"disable_content_logging,omitempty"`
	Metadata              map[string]string        `json:"metadata,omitempty"`
}

// UpdateVirtualKeyRequest is the payload for PUT /api/governance/virtual-keys/{id}.
// All provider configs are sent without IDs (nil ID = new), which causes Bifrost to
// delete all existing configs and recreate them — a full replacement.
//
// team_id and customer_id intentionally lack omitempty: a nil pointer marshals
// to JSON null, which Bifrost treats as an explicit clear of any existing
// association. Omitting them would leave a previous value in place.
//
// Budgets is a full replacement on update: the server reconciles by reset_duration,
// preserving current_usage for matched entries and deleting any not present in the
// request. The server's gate is `if req.Budgets != nil`, so:
//   - nil slice marshals to JSON null → server treats as untouched
//   - empty non-nil slice marshals to `[]` → server clears all VK budgets
//   - populated slice → reconcile
//
// MCPConfigs and Metadata are pointers for the same reason: Bifrost keeps the
// stored value when the field is omitted, so nil leaves it alone and a pointer
// to an empty value removes it.
//
// `omitempty` is intentionally NOT set on Budgets: Go's encoder treats both nil
// and empty slices as "empty" for omitempty purposes, which would collapse the
// "untouched" vs "clear" distinction. Sending `"budgets": null` for nil is fine
// because the server decodes JSON null to a nil Go slice.
type UpdateVirtualKeyRequest struct {
	Name            *string                  `json:"name,omitempty"`
	Description     *string                  `json:"description,omitempty"`
	ProviderConfigs []VKProviderConfigCreate `json:"provider_configs,omitempty"`
	MCPConfigs      *[]VKMCPConfig           `json:"mcp_configs,omitempty"`
	TeamID          *string                  `json:"team_id"`
	CustomerID      *string                  `json:"customer_id"`
	Budgets         []VKBudget               `json:"budgets"`
	RateLimit       *VKRateLimit             `json:"rate_limit,omitempty"`
	IsActive        *bool                    `json:"is_active,omitempty"`
	CalendarAligned *bool                    `json:"calendar_aligned,omitempty"`
	Metadata        *map[string]string       `json:"metadata,omitempty"`
	// No omitempty: Bifrost reads an omitted field as "unchanged" and null as "inherit".
	DisableContentLogging *bool `json:"disable_content_logging"`
}

// CreateVirtualKey calls POST /api/governance/virtual-keys.
func (c *BifrostClient) CreateVirtualKey(ctx context.Context, req CreateVirtualKeyRequest) (*VirtualKeyResponse, error) {
	var envelope createVKResponse
	if err := c.doRequest(ctx, http.MethodPost, "/api/governance/virtual-keys", req, &envelope); err != nil {
		return nil, err
	}
	return &envelope.VirtualKey, nil
}

// GetVirtualKey calls GET /api/governance/virtual-keys/{id}.
func (c *BifrostClient) GetVirtualKey(ctx context.Context, id string) (*VirtualKeyResponse, error) {
	var envelope getVKResponse
	if err := c.doRequest(ctx, http.MethodGet, "/api/governance/virtual-keys/"+url.PathEscape(id), nil, &envelope); err != nil {
		return nil, err
	}
	return &envelope.VirtualKey, nil
}

// UpdateVirtualKey calls PUT /api/governance/virtual-keys/{id}.
func (c *BifrostClient) UpdateVirtualKey(ctx context.Context, id string, req UpdateVirtualKeyRequest) (*VirtualKeyResponse, error) {
	var envelope createVKResponse
	if err := c.doRequest(ctx, http.MethodPut, "/api/governance/virtual-keys/"+url.PathEscape(id), req, &envelope); err != nil {
		return nil, err
	}
	return &envelope.VirtualKey, nil
}

// DeleteVirtualKey calls DELETE /api/governance/virtual-keys/{id}.
func (c *BifrostClient) DeleteVirtualKey(ctx context.Context, id string) error {
	return c.doRequest(ctx, http.MethodDelete, "/api/governance/virtual-keys/"+url.PathEscape(id), nil, nil)
}

// ─── Model Config API types ───────────────────────────────────────────────────

// ModelConfigResponse mirrors the ModelConfig JSON returned by Bifrost
// ("model limits" in the UI): a standalone set of budgets and a rate limit
// applied to a model, optionally narrowed to a provider and a scope.
type ModelConfigResponse struct {
	ID        string       `json:"id"`
	ModelName string       `json:"model_name"`
	Provider  *string      `json:"provider,omitempty"`
	Scope     string       `json:"scope"`
	ScopeID   *string      `json:"scope_id,omitempty"`
	Budgets   []VKBudget   `json:"budgets,omitempty"`
	RateLimit *VKRateLimit `json:"rate_limit,omitempty"`
}

type modelConfigEnvelope struct {
	ModelConfig ModelConfigResponse `json:"model_config"`
}

// CreateModelConfigRequest is the payload for POST /api/governance/model-configs.
type CreateModelConfigRequest struct {
	ModelName string       `json:"model_name"`
	Provider  *string      `json:"provider,omitempty"`
	Scope     string       `json:"scope,omitempty"`
	ScopeID   *string      `json:"scope_id,omitempty"`
	Budgets   []VKBudget   `json:"budgets,omitempty"`
	RateLimit *VKRateLimit `json:"rate_limit,omitempty"`
}

// UpdateModelConfigRequest is the payload for PUT /api/governance/model-configs/{id}.
// Scope and scope_id cannot be changed in place.
//
// Budgets follows the same nil/[]/populated contract as UpdateVirtualKeyRequest.
// RateLimit is cleared server-side when both max limits are nil, so callers send
// an empty object to remove it.
type UpdateModelConfigRequest struct {
	ModelName *string      `json:"model_name,omitempty"`
	Provider  *string      `json:"provider,omitempty"`
	Budgets   []VKBudget   `json:"budgets"`
	RateLimit *VKRateLimit `json:"rate_limit,omitempty"`
}

// CreateModelConfig calls POST /api/governance/model-configs.
func (c *BifrostClient) CreateModelConfig(ctx context.Context, req CreateModelConfigRequest) (*ModelConfigResponse, error) {
	var envelope modelConfigEnvelope
	if err := c.doRequest(ctx, http.MethodPost, "/api/governance/model-configs", req, &envelope); err != nil {
		return nil, err
	}
	return &envelope.ModelConfig, nil
}

// GetModelConfig calls GET /api/governance/model-configs/{id}.
func (c *BifrostClient) GetModelConfig(ctx context.Context, id string) (*ModelConfigResponse, error) {
	var envelope modelConfigEnvelope
	if err := c.doRequest(ctx, http.MethodGet, "/api/governance/model-configs/"+url.PathEscape(id), nil, &envelope); err != nil {
		return nil, err
	}
	return &envelope.ModelConfig, nil
}

// UpdateModelConfig calls PUT /api/governance/model-configs/{id}.
func (c *BifrostClient) UpdateModelConfig(ctx context.Context, id string, req UpdateModelConfigRequest) (*ModelConfigResponse, error) {
	var envelope modelConfigEnvelope
	if err := c.doRequest(ctx, http.MethodPut, "/api/governance/model-configs/"+url.PathEscape(id), req, &envelope); err != nil {
		return nil, err
	}
	return &envelope.ModelConfig, nil
}

// DeleteModelConfig calls DELETE /api/governance/model-configs/{id}.
func (c *BifrostClient) DeleteModelConfig(ctx context.Context, id string) error {
	return c.doRequest(ctx, http.MethodDelete, "/api/governance/model-configs/"+url.PathEscape(id), nil, nil)
}

// ─── MCP client API ───────────────────────────────────────────────────────────

// MCPTLSConfig is the tls_config block of an MCP client request.
type MCPTLSConfig struct {
	InsecureSkipVerify bool   `json:"insecure_skip_verify"`
	CACertPEM          string `json:"ca_cert_pem,omitempty"`
}

// MCPClientUpdateRequest is the payload for PUT /api/mcp/client/{id}. Bifrost
// applies it as a patch, so every managed field is always sent: an empty list
// or map clears the stored value.
type MCPClientUpdateRequest struct {
	Name                   string             `json:"name"`
	Disabled               bool               `json:"disabled"`
	AllowByDefault         bool               `json:"allow_by_default"`
	IsCodeModeClient       bool               `json:"is_code_mode_client"`
	IsPingAvailable        bool               `json:"is_ping_available"`
	NeedsSessionStickiness *bool              `json:"needs_session_stickiness,omitempty"`
	ToolSyncInterval       int64              `json:"tool_sync_interval"`
	ToolExecutionTimeout   int64              `json:"tool_execution_timeout"`
	MaxInstructionsLength  int64              `json:"max_instructions_length"`
	Headers                map[string]string  `json:"headers"`
	AllowedExtraHeaders    []string           `json:"allowed_extra_headers"`
	ToolPricing            map[string]float64 `json:"tool_pricing"`
	ToolsToExecute         []string           `json:"tools_to_execute"`
	ToolsToAutoExecute     []string           `json:"tools_to_auto_execute"`
	TLSConfig              *MCPTLSConfig      `json:"tls_config,omitempty"`
}

// MCPClientCreateRequest is the payload for POST /api/mcp/client. Connection
// fields and auth_type cannot be changed after creation.
type MCPClientCreateRequest struct {
	MCPClientUpdateRequest
	ClientID         string                  `json:"client_id"`
	EndpointSlug     string                  `json:"endpoint_slug,omitempty"`
	ConnectionType   string                  `json:"connection_type"`
	ConnectionString string                  `json:"connection_string,omitempty"`
	StdioConfig      *schemas.MCPStdioConfig `json:"stdio_config,omitempty"`
	AuthType         string                  `json:"auth_type"`
}

type listMCPClientsResponse struct {
	Clients []struct {
		Config *schemas.MCPClientConfig `json:"config"`
	} `json:"clients"`
}

// CreateMCPClient calls POST /api/mcp/client. Bifrost connects to the server
// before answering and returns no body worth decoding; read the client back
// by the client_id sent in the request.
func (c *BifrostClient) CreateMCPClient(ctx context.Context, req MCPClientCreateRequest) error {
	return c.doRequest(ctx, http.MethodPost, "/api/mcp/client", req, nil)
}

// GetMCPClient finds an MCP client by client_id. There is no single-client
// GET endpoint, so it filters the list. Returns a 404 APIError when missing.
func (c *BifrostClient) GetMCPClient(ctx context.Context, id string) (*schemas.MCPClientConfig, error) {
	var resp listMCPClientsResponse
	if err := c.doRequest(ctx, http.MethodGet, "/api/mcp/clients?server="+url.QueryEscape(id), nil, &resp); err != nil {
		return nil, err
	}
	for _, cl := range resp.Clients {
		if cl.Config != nil && cl.Config.ID == id {
			return cl.Config, nil
		}
	}
	return nil, &APIError{StatusCode: http.StatusNotFound, Body: "MCP client " + id + " not found"}
}

// FindMCPClientByName finds an MCP client by its exact name.
func (c *BifrostClient) FindMCPClientByName(ctx context.Context, name string) (*schemas.MCPClientConfig, error) {
	var resp listMCPClientsResponse
	if err := c.doRequest(ctx, http.MethodGet, "/api/mcp/clients?limit=100&search="+url.QueryEscape(name), nil, &resp); err != nil {
		return nil, err
	}
	for _, cl := range resp.Clients {
		if cl.Config != nil && cl.Config.Name == name {
			return cl.Config, nil
		}
	}
	return nil, &APIError{StatusCode: http.StatusNotFound, Body: "MCP client " + name + " not found"}
}

// UpdateMCPClient calls PUT /api/mcp/client/{id}.
func (c *BifrostClient) UpdateMCPClient(ctx context.Context, id string, req MCPClientUpdateRequest) error {
	return c.doRequest(ctx, http.MethodPut, "/api/mcp/client/"+url.PathEscape(id), req, nil)
}

// DeleteMCPClient calls DELETE /api/mcp/client/{id}.
func (c *BifrostClient) DeleteMCPClient(ctx context.Context, id string) error {
	return c.doRequest(ctx, http.MethodDelete, "/api/mcp/client/"+url.PathEscape(id), nil, nil)
}
