package resources

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	bifrostclient "github.com/airhelp-osp/terraform-provider-bifrost/internal/client"
)

var _ resource.Resource = &VirtualKeyResource{}
var _ resource.ResourceWithImportState = &VirtualKeyResource{}
var _ resource.ResourceWithConfigValidators = &VirtualKeyResource{}

// NewVirtualKeyResource returns a new VirtualKeyResource.
func NewVirtualKeyResource() resource.Resource {
	return &VirtualKeyResource{}
}

// VirtualKeyResource manages bifrost_virtual_key resources.
type VirtualKeyResource struct {
	client *bifrostclient.BifrostClient
}

// ── Model types ───────────────────────────────────────────────────────────────

type VirtualKeyResourceModel struct {
	ID              types.String            `tfsdk:"id"`
	Name            types.String            `tfsdk:"name"`
	Description     types.String            `tfsdk:"description"`
	Value           types.String            `tfsdk:"value"`
	IsActive        types.Bool              `tfsdk:"is_active"`
	TeamID          types.String            `tfsdk:"team_id"`
	CustomerID      types.String            `tfsdk:"customer_id"`
	ProviderConfigs []VKProviderConfigModel `tfsdk:"provider_configs"`
	MCPConfigs      []VKMCPConfigModel      `tfsdk:"mcp_configs"`
	Budgets         []VKBudgetModel         `tfsdk:"budgets"`
	RateLimit       *VKRateLimitModel       `tfsdk:"rate_limit"`
	CalendarAligned types.Bool              `tfsdk:"calendar_aligned"`
	ContentLogging  types.String            `tfsdk:"content_logging"`
	Metadata        types.Map               `tfsdk:"metadata"`
}

const (
	contentLoggingInherit  = "inherit"
	contentLoggingEnabled  = "enabled"
	contentLoggingDisabled = "disabled"
)

type VKProviderConfigModel struct {
	Provider      types.String      `tfsdk:"provider"`
	Weight        types.Float64     `tfsdk:"weight"`
	AllowedModels []types.String    `tfsdk:"allowed_models"`
	KeyIDs        []types.String    `tfsdk:"key_ids"`
	Budgets       []VKBudgetModel   `tfsdk:"budgets"`
	RateLimit     *VKRateLimitModel `tfsdk:"rate_limit"`
}

type VKMCPConfigModel struct {
	MCPClientName  types.String   `tfsdk:"mcp_client_name"`
	ToolsToExecute []types.String `tfsdk:"tools_to_execute"`
}

type VKBudgetModel struct {
	MaxLimit        types.Float64 `tfsdk:"max_limit"`
	ResetDuration   types.String  `tfsdk:"reset_duration"`
	CalendarAligned types.Bool    `tfsdk:"calendar_aligned"`
}

type VKRateLimitModel struct {
	TokenMaxLimit        types.Int64  `tfsdk:"token_max_limit"`
	TokenResetDuration   types.String `tfsdk:"token_reset_duration"`
	RequestMaxLimit      types.Int64  `tfsdk:"request_max_limit"`
	RequestResetDuration types.String `tfsdk:"request_reset_duration"`
}

// ── Schema ────────────────────────────────────────────────────────────────────

func (r *VirtualKeyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_virtual_key"
}

var budgetsSchema = schema.ListNestedAttribute{
	MarkdownDescription: "Budget configurations. Bifrost v1.5.0+ supports multiple budgets per virtual key (or per provider config) " +
		"as long as each entry has a unique `reset_duration`. `reset_duration` accepts Bifrost duration strings such as " +
		"`1d`, `1w`, or `1M`. Sending an empty list clears all existing budgets on update.",
	Description: "Budget configurations (multi-budget; each must have a unique reset_duration).",
	Optional:    true,
	NestedObject: schema.NestedAttributeObject{
		Attributes: map[string]schema.Attribute{
			"max_limit": schema.Float64Attribute{
				MarkdownDescription: "Maximum budget in dollars.",
				Description:         "Maximum budget in dollars.",
				Required:            true,
			},
			"reset_duration": schema.StringAttribute{
				MarkdownDescription: "Budget reset period (e.g. `1d`, `1w`, `1M`). Must be unique within the list.",
				Description:         "Budget reset period (e.g. '1d', '1w', '1M').",
				Required:            true,
			},
			"calendar_aligned": schema.BoolAttribute{
				MarkdownDescription: "**Deprecated**: Bifrost ignores calendar alignment on individual budgets. " +
					"Use the virtual key's top-level `calendar_aligned` instead.",
				Description:        "Deprecated: ignored by Bifrost; use the virtual key's top-level calendar_aligned.",
				DeprecationMessage: "Bifrost ignores calendar alignment on individual budgets. Set calendar_aligned on the bifrost_virtual_key itself instead.",
				Optional:           true,
				Computed:           true,
				Default:            booldefault.StaticBool(false),
			},
		},
	},
}

var rateLimitSchema = schema.SingleNestedAttribute{
	MarkdownDescription: "Rate-limit configuration. Reset durations accept Bifrost duration strings such as `1m` or `1h`.",
	Description:         "Rate limit configuration.",
	Optional:            true,
	Attributes: map[string]schema.Attribute{
		"token_max_limit": schema.Int64Attribute{
			MarkdownDescription: "Maximum token count per window. At least one of `token_max_limit` and `request_max_limit` must be set.",
			Description:         "Maximum token count per window.",
			Optional:            true,
			Validators: []validator.Int64{
				// Bifrost deletes a rate limit with neither max limit set, which
				// would leave state without the planned rate_limit block.
				int64validator.AtLeastOneOf(path.MatchRelative().AtParent().AtName("request_max_limit")),
			},
		},
		"token_reset_duration": schema.StringAttribute{
			MarkdownDescription: "Token-limit reset window (e.g. `1m`, `1h`).",
			Description:         "Token limit reset window (e.g. '1m', '1h').",
			Optional:            true,
		},
		"request_max_limit": schema.Int64Attribute{
			MarkdownDescription: "Maximum request count per window. At least one of `token_max_limit` and `request_max_limit` must be set.",
			Description:         "Maximum request count per window.",
			Optional:            true,
		},
		"request_reset_duration": schema.StringAttribute{
			MarkdownDescription: "Request-limit reset window (e.g. `1m`, `1h`).",
			Description:         "Request limit reset window (e.g. '1m', '1h').",
			Optional:            true,
		},
	},
}

func (r *VirtualKeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a [Bifrost virtual key](https://github.com/maximhq/bifrost) — a governance " +
			"token that scopes upstream provider access by allowed providers, models, budgets, and rate limits.",
		Description: "Manages a Bifrost virtual key (governance token).",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "UUID assigned by Bifrost at creation time.",
				Description:         "UUID assigned by Bifrost.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Human-readable name for the virtual key.",
				Description:         "Human-readable name for the virtual key.",
				Required:            true,
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "Optional description.",
				Description:         "Optional description.",
				Optional:            true,
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"value": schema.StringAttribute{
				MarkdownDescription: "The `sk-bf-...` token. Set only on create; preserved from state on subsequent reads " +
					"(Bifrost does not return it after creation).",
				Description: "The sk-bf-... token. Set only on create; preserved from state on subsequent reads.",
				Computed:    true,
				Sensitive:   true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"is_active": schema.BoolAttribute{
				MarkdownDescription: "Whether the virtual key is active. Defaults to `true`.",
				Description:         "Whether the virtual key is active.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(true),
			},
			"team_id": schema.StringAttribute{
				MarkdownDescription: "Team UUID to associate with this key. **Mutually exclusive** with `customer_id`. " +
					"_Note: teams are an enterprise feature._",
				Description: "Team UUID to associate with this key (mutually exclusive with customer_id).",
				Optional:    true,
			},
			"customer_id": schema.StringAttribute{
				MarkdownDescription: "Customer UUID to associate with this key. **Mutually exclusive** with `team_id`. " +
					"_Note: customers are an enterprise feature._",
				Description: "Customer UUID to associate with this key (mutually exclusive with team_id).",
				Optional:    true,
			},
			"provider_configs": schema.ListNestedAttribute{
				MarkdownDescription: "Per-provider configuration restrictions. Each entry binds an upstream provider, " +
					"its allowed models, optional key IDs, and an optional budget/rate-limit override. Each provider may appear once.",
				Description: "Per-provider configuration restrictions for this virtual key.",
				Optional:    true,
				Validators:  []validator.List{uniqueProviderConfigs{}},
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"provider": schema.StringAttribute{
							MarkdownDescription: "Provider name (e.g. `bedrock`, `openai`).",
							Description:         "Provider name (e.g. 'bedrock', 'openai').",
							Required:            true,
						},
						"weight": schema.Float64Attribute{
							MarkdownDescription: "Routing weight for this provider (relative to other entries).",
							Description:         "Routing weight for this provider.",
							Optional:            true,
						},
						"allowed_models": schema.ListAttribute{
							MarkdownDescription: "Models permitted for this provider. Use `[\"*\"]` to allow all. " +
								"**Bifrost v1.5.0 changed the empty-list semantic**: `[]` now means _deny all_, " +
								"not _allow all_. Provider validates that `\"*\"` is not mixed with specific values.",
							Description: "Models permitted for this provider. ['*'] means all; [] means none (v1.5.0+).",
							Optional:    true,
							ElementType: types.StringType,
							Validators: []validator.List{
								listvalidator.UniqueValues(),
								WildcardNotMixed(),
							},
						},
						"key_ids": schema.ListAttribute{
							MarkdownDescription: "Specific key UUIDs to allow for this provider. " +
								"Use `[\"*\"]` for all keys, `[]` (or omit) to deny all (Bifrost v1.5.0 deny-by-default).",
							Description: "Specific key UUIDs to allow for this provider.",
							Optional:    true,
							ElementType: types.StringType,
							Validators: []validator.List{
								listvalidator.UniqueValues(),
								WildcardNotMixed(),
							},
						},
						"budgets":    budgetsSchema,
						"rate_limit": rateLimitSchema,
					},
				},
			},
			"mcp_configs": schema.ListNestedAttribute{
				MarkdownDescription: "MCP clients this key may use, and which of their tools. When set, the list is " +
					"authoritative: clients missing from it lose access, and `[]` removes all MCP access. When not set, " +
					"the key's MCP access is not managed by Terraform and is left as it is in Bifrost; removing the " +
					"attribute does not revoke access. Clients with `allow_by_default` are usable by keys without an " +
					"entry for them. Replacing a `bifrost_mcp_client` drops its entries, which the next apply restores.",
				Optional: true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"mcp_client_name": schema.StringAttribute{
							MarkdownDescription: "Name of the MCP client (`bifrost_mcp_client.name`).",
							Required:            true,
						},
						"tools_to_execute": schema.ListAttribute{
							MarkdownDescription: "Tools of the client this key may call. `[\"*\"]` allows all; `[]` allows none.",
							Required:            true,
							ElementType:         types.StringType,
							Validators: []validator.List{
								listvalidator.UniqueValues(),
								WildcardNotMixed(),
							},
						},
					},
				},
			},
			"budgets":    budgetsSchema,
			"rate_limit": rateLimitSchema,
			"metadata": schema.MapAttribute{
				MarkdownDescription: "Key-value labels for the virtual key (Bifrost v2.4.0+). Keys are 1-256 letters, digits, " +
					"`.`, `_` or `-`; values up to 512 characters; at most 50 entries.",
				Description: "Key-value labels for the virtual key (Bifrost v2.4.0+).",
				Optional:    true,
				ElementType: types.StringType,
			},
			"calendar_aligned": schema.BoolAttribute{
				MarkdownDescription: "Reset all of this key's budgets (including per-provider-config ones) at calendar " +
					"boundaries in UTC (start of day/week/month/quarter/year) instead of on a rolling window. " +
					"Only applies to `d`, `w`, `M`, `Q` and `Y` durations. Defaults to `false`.",
				Description: "Reset all budgets at calendar boundaries instead of on a rolling window.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
			},
			"content_logging": schema.StringAttribute{
				MarkdownDescription: "Content logging for this key's traffic (`disable_content_logging` in the Bifrost API): " +
					"`inherit` (default) applies the gateway setting. `disabled` keeps request and response content out of " +
					"the log store and out of OpenTelemetry export only: other observability connectors follow their own " +
					"content logging setting, the log row is still written without content, with " +
					"`retain_content_in_object_storage` on an object-storage-backed log store the full payload is still kept " +
					"there as hidden content, and when `allow_per_request_content_storage_override` is on the " +
					"`x-bf-disable-content-logging` request header takes precedence for the log store. `enabled` forces " +
					"content into the log store even when the gateway setting disables it; observability connectors keep " +
					"their own setting.",
				Description: "Content logging for this key's traffic: inherit (default), enabled or disabled.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString(contentLoggingInherit),
				Validators: []validator.String{
					stringvalidator.OneOf(contentLoggingInherit, contentLoggingEnabled, contentLoggingDisabled),
				},
			},
		},
	}
}

// ── CRUD ──────────────────────────────────────────────────────────────────────

func (r *VirtualKeyResource) ConfigValidators(_ context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		resourcevalidator.Conflicting(
			path.MatchRoot("team_id"),
			path.MatchRoot("customer_id"),
		),
	}
}

func (r *VirtualKeyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*bifrostclient.BifrostClient)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data type",
			fmt.Sprintf("Expected *client.BifrostClient, got %T", req.ProviderData))
		return
	}
	r.client = client
}

func (r *VirtualKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan VirtualKeyResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "creating Bifrost virtual key", map[string]any{"name": plan.Name.ValueString()})

	createReq := vkModelToCreateRequest(plan)

	apiResp, err := r.client.CreateVirtualKey(ctx, createReq)
	if err != nil {
		resp.Diagnostics.AddError("Error creating virtual key", err.Error())
		return
	}
	if len(plan.MCPConfigs) > 0 {
		value := apiResp.Value
		if apiResp, err = r.client.GetVirtualKey(ctx, apiResp.ID); err != nil {
			resp.Diagnostics.AddError("Error reading virtual key after create", err.Error())
			return
		}
		apiResp.Value = value
	}

	newState := vkResponseToModel(apiResp, &plan)

	tflog.Debug(ctx, "created Bifrost virtual key", map[string]any{"id": newState.ID.ValueString()})
	resp.Diagnostics.Append(resp.State.Set(ctx, newState)...)
}

func (r *VirtualKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state VirtualKeyResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "reading Bifrost virtual key", map[string]any{"id": state.ID.ValueString()})

	apiResp, err := r.client.GetVirtualKey(ctx, state.ID.ValueString())
	if err != nil {
		if bifrostclient.IsNotFound(err) {
			tflog.Debug(ctx, "Bifrost virtual key not found, removing from state",
				map[string]any{"id": state.ID.ValueString()})
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading virtual key", err.Error())
		return
	}

	newState := vkResponseToModel(apiResp, &state)

	// After an import, adopt the key's MCP access when it has any so the
	// configured mcp_configs plans cleanly.
	if importing, diags := req.Private.GetKey(ctx, vkImportedKey); len(importing) > 0 && !diags.HasError() {
		if len(apiResp.MCPConfigs) > 0 {
			newState.MCPConfigs = apiRespToMCPConfigs(apiResp.MCPConfigs, nil)
		}
		resp.Diagnostics.Append(resp.Private.SetKey(ctx, vkImportedKey, nil)...)
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, newState)...)
}

func (r *VirtualKeyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan VirtualKeyResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var state VirtualKeyResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "updating Bifrost virtual key", map[string]any{"id": state.ID.ValueString()})

	updateReq := vkModelToUpdateRequest(plan, state)
	if plan.MCPConfigs != nil {
		current, err := r.client.GetVirtualKey(ctx, state.ID.ValueString())
		if err != nil {
			resp.Diagnostics.AddError("Error reading virtual key MCP configs", err.Error())
			return
		}
		mcp := modelToVKMCPConfigs(plan.MCPConfigs, current.MCPConfigs)
		updateReq.MCPConfigs = &mcp
	}

	apiResp, err := r.client.UpdateVirtualKey(ctx, state.ID.ValueString(), updateReq)
	if err != nil {
		resp.Diagnostics.AddError("Error updating virtual key", err.Error())
		return
	}

	newState := vkResponseToModel(apiResp, &plan)

	// Preserve the sk-bf-... value from state (not returned by update).
	if newState.Value.IsNull() || newState.Value.IsUnknown() || newState.Value.ValueString() == "" {
		newState.Value = state.Value
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, newState)...)
}

func (r *VirtualKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state VirtualKeyResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "deleting Bifrost virtual key", map[string]any{"id": state.ID.ValueString()})

	err := r.client.DeleteVirtualKey(ctx, state.ID.ValueString())
	if err != nil && !bifrostclient.IsNotFound(err) {
		resp.Diagnostics.AddError("Error deleting virtual key", err.Error())
		return
	}
}

const vkImportedKey = "imported"

func (r *VirtualKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, vkImportedKey, []byte("true"))...)
}

// ── Conversion helpers ────────────────────────────────────────────────────────

func vkModelToCreateRequest(m VirtualKeyResourceModel) bifrostclient.CreateVirtualKeyRequest {
	req := bifrostclient.CreateVirtualKeyRequest{
		Name:            m.Name.ValueString(),
		Description:     m.Description.ValueString(),
		CalendarAligned: m.CalendarAligned.ValueBool(),
	}

	if !m.IsActive.IsNull() && !m.IsActive.IsUnknown() {
		v := m.IsActive.ValueBool()
		req.IsActive = &v
	}
	req.DisableContentLogging = contentLoggingToAPI(m.ContentLogging)
	if !m.TeamID.IsNull() && !m.TeamID.IsUnknown() && m.TeamID.ValueString() != "" {
		v := m.TeamID.ValueString()
		req.TeamID = &v
	}
	if !m.CustomerID.IsNull() && !m.CustomerID.IsUnknown() && m.CustomerID.ValueString() != "" {
		v := m.CustomerID.ValueString()
		req.CustomerID = &v
	}
	if m.Budgets != nil {
		req.Budgets = modelToBudgets(m.Budgets)
	}
	if m.RateLimit != nil {
		req.RateLimit = modelToRateLimit(m.RateLimit)
	}
	for _, pc := range m.ProviderConfigs {
		req.ProviderConfigs = append(req.ProviderConfigs, modelToVKProviderConfigCreate(pc))
	}
	req.MCPConfigs = modelToVKMCPConfigs(m.MCPConfigs, nil)
	req.Metadata = stringMapValues(m.Metadata)
	return req
}

func vkModelToUpdateRequest(m, state VirtualKeyResourceModel) bifrostclient.UpdateVirtualKeyRequest {
	name := m.Name.ValueString()
	desc := m.Description.ValueString()
	req := bifrostclient.UpdateVirtualKeyRequest{
		Name:            &name,
		Description:     &desc,
		CalendarAligned: m.CalendarAligned.ValueBoolPointer(),
	}

	if !m.IsActive.IsNull() && !m.IsActive.IsUnknown() {
		v := m.IsActive.ValueBool()
		req.IsActive = &v
	}

	req.DisableContentLogging = contentLoggingToAPI(m.ContentLogging)

	// team_id and customer_id are always sent so a removed config attribute
	// becomes a JSON null on the wire, which Bifrost treats as an explicit
	// clear. Unknown values are skipped (treated like absent).
	if !m.TeamID.IsUnknown() && !m.TeamID.IsNull() && m.TeamID.ValueString() != "" {
		v := m.TeamID.ValueString()
		req.TeamID = &v
	}
	if !m.CustomerID.IsUnknown() && !m.CustomerID.IsNull() && m.CustomerID.ValueString() != "" {
		v := m.CustomerID.ValueString()
		req.CustomerID = &v
	}

	// Always send budgets on update so the wire payload reflects exactly what
	// the user declared: an empty list marshals to `[]` (server clears all
	// budgets), a populated list triggers server-side reconciliation by
	// reset_duration, preserving current_usage for matched entries.
	req.Budgets = modelToBudgets(m.Budgets)
	if req.Budgets == nil {
		req.Budgets = []bifrostclient.VKBudget{}
	}

	if m.RateLimit != nil {
		req.RateLimit = modelToRateLimit(m.RateLimit)
	} else {
		req.RateLimit = &bifrostclient.VKRateLimit{}
	}

	for _, pc := range m.ProviderConfigs {
		req.ProviderConfigs = append(req.ProviderConfigs, modelToVKProviderConfigCreate(pc))
	}

	// Bifrost keeps metadata when the field is omitted, so a removed attribute
	// is sent as an empty map to clear it.
	if md := stringMapValues(m.Metadata); md != nil {
		req.Metadata = &md
	} else if !state.Metadata.IsNull() {
		req.Metadata = &map[string]string{}
	}
	return req
}

// modelToVKMCPConfigs converts mcp_configs to the wire shape. An entry for a
// client the key already has carries that entry's ID: Bifrost allows one entry
// per client and would reject a second one created alongside it.
func modelToVKMCPConfigs(ms []VKMCPConfigModel, current []bifrostclient.VKMCPConfigResponse) []bifrostclient.VKMCPConfig {
	idByName := make(map[string]uint, len(current))
	for _, c := range current {
		idByName[c.MCPClient.Name] = c.ID
	}
	out := make([]bifrostclient.VKMCPConfig, 0, len(ms))
	for _, m := range ms {
		mc := bifrostclient.VKMCPConfig{
			MCPClientName:  m.MCPClientName.ValueString(),
			ToolsToExecute: stringValues(m.ToolsToExecute),
		}
		if id, ok := idByName[mc.MCPClientName]; ok {
			mc.ID = &id
		}
		out = append(out, mc)
	}
	return out
}

// modelToBudgets converts a TF list of budget models into the wire shape.
// Returns nil for a nil input so create requests can omit the field; returns
// an empty (non-nil) slice for an explicit empty list so callers can choose
// to send `[]` and clear existing budgets server-side.
func modelToBudgets(ms []VKBudgetModel) []bifrostclient.VKBudget {
	if ms == nil {
		return nil
	}
	out := make([]bifrostclient.VKBudget, 0, len(ms))
	for _, m := range ms {
		out = append(out, bifrostclient.VKBudget{
			MaxLimit:      m.MaxLimit.ValueFloat64(),
			ResetDuration: m.ResetDuration.ValueString(),
		})
	}
	return out
}

func modelToRateLimit(m *VKRateLimitModel) *bifrostclient.VKRateLimit {
	if m == nil {
		return nil
	}
	rl := &bifrostclient.VKRateLimit{}
	if !m.TokenMaxLimit.IsNull() && !m.TokenMaxLimit.IsUnknown() {
		v := m.TokenMaxLimit.ValueInt64()
		rl.TokenMaxLimit = &v
	}
	if !m.TokenResetDuration.IsNull() && !m.TokenResetDuration.IsUnknown() {
		v := m.TokenResetDuration.ValueString()
		rl.TokenResetDuration = &v
	}
	if !m.RequestMaxLimit.IsNull() && !m.RequestMaxLimit.IsUnknown() {
		v := m.RequestMaxLimit.ValueInt64()
		rl.RequestMaxLimit = &v
	}
	if !m.RequestResetDuration.IsNull() && !m.RequestResetDuration.IsUnknown() {
		v := m.RequestResetDuration.ValueString()
		rl.RequestResetDuration = &v
	}
	return rl
}

func modelToVKProviderConfigCreate(pc VKProviderConfigModel) bifrostclient.VKProviderConfigCreate {
	c := bifrostclient.VKProviderConfigCreate{
		Provider: pc.Provider.ValueString(),
		Weight:   pc.Weight.ValueFloat64(),
	}
	for _, m := range pc.AllowedModels {
		c.AllowedModels = append(c.AllowedModels, m.ValueString())
	}
	for _, k := range pc.KeyIDs {
		c.KeyIDs = append(c.KeyIDs, k.ValueString())
	}
	if pc.Budgets != nil {
		c.Budgets = modelToBudgets(pc.Budgets)
	}
	if pc.RateLimit != nil {
		c.RateLimit = modelToRateLimit(pc.RateLimit)
	}
	return c
}

// vkResponseToModel maps a VirtualKeyResponse to TF state, preserving the sk-bf-... value
// from prior state (the API does not return it after create).
func vkResponseToModel(apiResp *bifrostclient.VirtualKeyResponse, prior *VirtualKeyResourceModel) *VirtualKeyResourceModel {
	m := &VirtualKeyResourceModel{
		ID:              types.StringValue(apiResp.ID),
		Name:            types.StringValue(apiResp.Name),
		Description:     types.StringValue(apiResp.Description),
		IsActive:        types.BoolValue(apiResp.IsActive),
		CalendarAligned: types.BoolValue(apiResp.CalendarAligned),
		ContentLogging:  contentLoggingFromAPI(apiResp.DisableContentLogging),
	}

	if apiResp.Value != "" {
		m.Value = types.StringValue(apiResp.Value)
	} else if prior != nil {
		m.Value = prior.Value
	} else {
		m.Value = types.StringNull()
	}

	if apiResp.TeamID != nil {
		m.TeamID = types.StringValue(*apiResp.TeamID)
	} else {
		m.TeamID = types.StringNull()
	}
	if apiResp.CustomerID != nil {
		m.CustomerID = types.StringValue(*apiResp.CustomerID)
	} else {
		m.CustomerID = types.StringNull()
	}

	var priorBudgets []VKBudgetModel
	if prior != nil {
		priorBudgets = prior.Budgets
	}
	m.Budgets = apiRespToBudgets(apiResp.Budgets, priorBudgets)
	m.RateLimit = apiRespToRateLimitModel(apiResp.RateLimit)
	m.Metadata = types.MapNull(types.StringType)
	if len(apiResp.Metadata) > 0 {
		m.Metadata, _ = types.MapValueFrom(context.Background(), types.StringType, apiResp.Metadata)
	} else if prior != nil && !prior.Metadata.IsNull() && !prior.Metadata.IsUnknown() {
		m.Metadata = types.MapValueMust(types.StringType, map[string]attr.Value{})
	}
	if prior != nil && prior.MCPConfigs != nil {
		m.MCPConfigs = apiRespToMCPConfigs(apiResp.MCPConfigs, prior.MCPConfigs)
	}

	priorPCByProvider := map[string]VKProviderConfigModel{}
	if prior != nil {
		for _, pc := range prior.ProviderConfigs {
			priorPCByProvider[pc.Provider.ValueString()] = pc
		}
	}
	for _, pc := range apiResp.ProviderConfigs {
		priorPC := priorPCByProvider[pc.Provider]
		m.ProviderConfigs = append(m.ProviderConfigs, apiRespToVKProviderConfigModel(pc, priorPC))
	}

	return m
}

// apiRespToBudgets converts the budgets list from an API response into TF state.
//
// The deprecated per-budget `calendar_aligned` is never stored by Bifrost, so it
// is carried over from prior state, matched by reset_duration (the key the
// server reconciles budgets on), and defaults to false.
//
// An empty server list is reported as-is so budgets removed outside Terraform
// show up as drift. It stays an empty (non-nil) list when prior had one, so a
// configured `budgets = []` doesn't flip to null.
func apiRespToBudgets(bs []bifrostclient.VKBudget, prior []VKBudgetModel) []VKBudgetModel {
	if len(bs) == 0 {
		if prior == nil {
			return nil
		}
		return []VKBudgetModel{}
	}
	priorIdx := make(map[string]int, len(prior))
	for i, pb := range prior {
		priorIdx[pb.ResetDuration.ValueString()] = i
	}
	out := make([]VKBudgetModel, 0, len(bs))
	for _, b := range bs {
		calAligned := types.BoolValue(false)
		if i, ok := priorIdx[b.ResetDuration]; ok {
			calAligned = prior[i].CalendarAligned
		}
		out = append(out, VKBudgetModel{
			MaxLimit:        types.Float64Value(b.MaxLimit),
			ResetDuration:   types.StringValue(b.ResetDuration),
			CalendarAligned: calAligned,
		})
	}
	rank := func(b VKBudgetModel) int {
		if i, ok := priorIdx[b.ResetDuration.ValueString()]; ok {
			return i
		}
		return len(prior)
	}
	slices.SortStableFunc(out, func(a, b VKBudgetModel) int {
		return cmp.Compare(rank(a), rank(b))
	})
	return out
}

// apiRespToMCPConfigs maps a key's MCP configs to mcp_configs, in the order of
// prior with new entries last. It is only called when mcp_configs is managed,
// so an empty server list stays an empty list.
func apiRespToMCPConfigs(api []bifrostclient.VKMCPConfigResponse, prior []VKMCPConfigModel) []VKMCPConfigModel {
	priorIdx := make(map[string]int, len(prior))
	for i, p := range prior {
		priorIdx[p.MCPClientName.ValueString()] = i
	}
	out := make([]VKMCPConfigModel, 0, len(api))
	for _, c := range api {
		tools := make([]types.String, 0, len(c.ToolsToExecute))
		for _, t := range c.ToolsToExecute {
			tools = append(tools, types.StringValue(t))
		}
		out = append(out, VKMCPConfigModel{MCPClientName: types.StringValue(c.MCPClient.Name), ToolsToExecute: tools})
	}
	rank := func(m VKMCPConfigModel) int {
		if i, ok := priorIdx[m.MCPClientName.ValueString()]; ok {
			return i
		}
		return len(prior)
	}
	slices.SortStableFunc(out, func(a, b VKMCPConfigModel) int {
		return cmp.Compare(rank(a), rank(b))
	})
	return out
}

// apiRespToRateLimitModel maps the API rate limit into TF state. A nil API
// value is reported as-is so a rate limit removed outside Terraform shows up
// as drift.
func apiRespToRateLimitModel(rl *bifrostclient.VKRateLimit) *VKRateLimitModel {
	if rl == nil {
		return nil
	}
	m := &VKRateLimitModel{
		TokenMaxLimit:        types.Int64Null(),
		TokenResetDuration:   types.StringNull(),
		RequestMaxLimit:      types.Int64Null(),
		RequestResetDuration: types.StringNull(),
	}
	if rl.TokenMaxLimit != nil {
		m.TokenMaxLimit = types.Int64Value(*rl.TokenMaxLimit)
	}
	if rl.TokenResetDuration != nil {
		m.TokenResetDuration = types.StringValue(*rl.TokenResetDuration)
	}
	if rl.RequestMaxLimit != nil {
		m.RequestMaxLimit = types.Int64Value(*rl.RequestMaxLimit)
	}
	if rl.RequestResetDuration != nil {
		m.RequestResetDuration = types.StringValue(*rl.RequestResetDuration)
	}
	return m
}

// apiRespToVKProviderConfigModel maps an API provider-config entry into TF state.
func apiRespToVKProviderConfigModel(pc bifrostclient.VKProviderConfigResponse, prior VKProviderConfigModel) VKProviderConfigModel {
	m := VKProviderConfigModel{
		Provider: types.StringValue(pc.Provider),
		KeyIDs:   apiRespToKeyIDs(pc, prior.KeyIDs),
	}
	if pc.Weight != nil {
		m.Weight = types.Float64Value(*pc.Weight)
	}
	for _, am := range pc.AllowedModels {
		m.AllowedModels = append(m.AllowedModels, types.StringValue(am))
	}
	m.Budgets = apiRespToBudgets(pc.Budgets, prior.Budgets)
	m.RateLimit = apiRespToRateLimitModel(pc.RateLimit)
	return m
}

// apiRespToKeyIDs maps a provider config's key assignment to key_ids, with
// allow_all_keys as ["*"]. Bifrost doesn't keep the configured order, so prior
// is returned as-is when it holds the same IDs.
func apiRespToKeyIDs(pc bifrostclient.VKProviderConfigResponse, prior []types.String) []types.String {
	ids := make([]string, 0, len(pc.Keys))
	if pc.AllowAllKeys {
		ids = append(ids, "*")
	} else {
		for _, k := range pc.Keys {
			ids = append(ids, k.KeyID)
		}
	}
	if len(ids) == 0 {
		if prior == nil {
			return nil
		}
		return []types.String{}
	}

	priorSet := make(map[string]bool, len(prior))
	for _, p := range prior {
		priorSet[p.ValueString()] = true
	}
	same := len(ids) == len(priorSet)
	out := make([]types.String, 0, len(ids))
	for _, id := range ids {
		same = same && priorSet[id]
		out = append(out, types.StringValue(id))
	}
	if same {
		return prior
	}
	return out
}

func contentLoggingToAPI(v types.String) *bool {
	switch v.ValueString() {
	case contentLoggingEnabled:
		return new(false)
	case contentLoggingDisabled:
		return new(true)
	default:
		return nil
	}
}

func contentLoggingFromAPI(v *bool) types.String {
	switch {
	case v == nil:
		return types.StringValue(contentLoggingInherit)
	case *v:
		return types.StringValue(contentLoggingDisabled)
	default:
		return types.StringValue(contentLoggingEnabled)
	}
}

// stringMapValues returns the known string values of m, or nil when m is null
// or unknown.
func stringMapValues(m types.Map) map[string]string {
	if m.IsNull() || m.IsUnknown() {
		return nil
	}
	out := make(map[string]string, len(m.Elements()))
	for k, v := range m.Elements() {
		if s, ok := v.(types.String); ok {
			out[k] = s.ValueString()
		}
	}
	return out
}

// uniqueProviderConfigs rejects provider_configs naming a provider twice:
// Bifrost v2.6.0+ refuses it, and earlier versions keep only one of them.
type uniqueProviderConfigs struct{}

func (uniqueProviderConfigs) Description(_ context.Context) string {
	return "each provider may appear only once"
}

func (v uniqueProviderConfigs) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (uniqueProviderConfigs) ValidateList(_ context.Context, req validator.ListRequest, resp *validator.ListResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	seen := map[string]bool{}
	for i, el := range req.ConfigValue.Elements() {
		obj, ok := el.(types.Object)
		if !ok || obj.IsNull() || obj.IsUnknown() {
			continue
		}
		p, ok := obj.Attributes()["provider"].(types.String)
		if !ok || p.IsNull() || p.IsUnknown() {
			continue
		}
		if seen[p.ValueString()] {
			resp.Diagnostics.AddAttributeError(
				req.Path.AtListIndex(i).AtName("provider"),
				"Duplicate provider config",
				fmt.Sprintf("Provider %q appears more than once in provider_configs. A virtual key holds one config per provider.", p.ValueString()),
			)
		}
		seen[p.ValueString()] = true
	}
}
