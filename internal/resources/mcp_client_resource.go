package resources

import (
	"context"
	"fmt"
	"regexp"
	"time"

	"github.com/google/uuid"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/maximhq/bifrost/core/schemas"

	bifrostclient "github.com/airhelp-osp/terraform-provider-bifrost/internal/client"
)

var _ resource.Resource = &MCPClientResource{}
var _ resource.ResourceWithImportState = &MCPClientResource{}
var _ resource.ResourceWithValidateConfig = &MCPClientResource{}

// NewMCPClientResource returns a new MCPClientResource.
func NewMCPClientResource() resource.Resource {
	return &MCPClientResource{}
}

// MCPClientResource manages bifrost_mcp_client resources.
type MCPClientResource struct {
	client *bifrostclient.BifrostClient
}

type MCPClientResourceModel struct {
	ID                     types.String             `tfsdk:"id"`
	Name                   types.String             `tfsdk:"name"`
	EndpointSlug           types.String             `tfsdk:"endpoint_slug"`
	ConnectionType         types.String             `tfsdk:"connection_type"`
	ConnectionString       types.String             `tfsdk:"connection_string"`
	StdioConfig            *MCPStdioConfigModel     `tfsdk:"stdio_config"`
	TLSConfig              *MCPTLSConfigModel       `tfsdk:"tls_config"`
	AuthType               types.String             `tfsdk:"auth_type"`
	Headers                map[string]types.String  `tfsdk:"headers"`
	ToolsToExecute         []types.String           `tfsdk:"tools_to_execute"`
	ToolsToAutoExecute     []types.String           `tfsdk:"tools_to_auto_execute"`
	AllowedExtraHeaders    []types.String           `tfsdk:"allowed_extra_headers"`
	ToolPricing            map[string]types.Float64 `tfsdk:"tool_pricing"`
	AllowByDefault         types.Bool               `tfsdk:"allow_by_default"`
	Disabled               types.Bool               `tfsdk:"disabled"`
	IsCodeModeClient       types.Bool               `tfsdk:"is_code_mode_client"`
	IsPingAvailable        types.Bool               `tfsdk:"is_ping_available"`
	NeedsSessionStickiness types.Bool               `tfsdk:"needs_session_stickiness"`
	ToolSyncInterval       types.Int64              `tfsdk:"tool_sync_interval"`
	ToolExecutionTimeout   types.Int64              `tfsdk:"tool_execution_timeout"`
	MaxInstructionsLength  types.Int64              `tfsdk:"max_instructions_length"`
}

type MCPStdioConfigModel struct {
	Command types.String   `tfsdk:"command"`
	Args    []types.String `tfsdk:"args"`
	Envs    []types.String `tfsdk:"envs"`
}

type MCPTLSConfigModel struct {
	InsecureSkipVerify types.Bool   `tfsdk:"insecure_skip_verify"`
	CACertPEM          types.String `tfsdk:"ca_cert_pem"`
}

func (r *MCPClientResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_mcp_client"
}

var mcpClientNameRegexp = regexp.MustCompile(`^[\x21-\x2C\x2E-\x2F\x3A-\x7E][\x21-\x2C\x2E-\x7E]*$`)

func emptyStringList() types.List {
	return types.ListValueMust(types.StringType, []attr.Value{})
}

func toolListAttribute(md string) schema.ListAttribute {
	return schema.ListAttribute{
		MarkdownDescription: md,
		Optional:            true,
		Computed:            true,
		ElementType:         types.StringType,
		Default:             listdefault.StaticValue(emptyStringList()),
		Validators: []validator.List{
			listvalidator.UniqueValues(),
			WildcardNotMixed(),
		},
	}
}

func (r *MCPClientResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a Bifrost MCP client: an MCP server Bifrost connects to and exposes tools from. " +
			"Bifrost connects to the server when the client is created, so the server must be reachable from Bifrost. " +
			"Only the `none` and `headers` auth types are supported; OAuth, per-user and token-exchange clients " +
			"need an interactive flow. Which virtual keys may use the client is set on `bifrost_virtual_key.mcp_configs`.",
		Description: "Manages a Bifrost MCP client (an MCP server Bifrost connects to).",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Client ID (UUID) of the MCP client.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Unique client name. Tool names are prefixed with it. ASCII only; no spaces or hyphens, " +
					"and it cannot start with a digit.",
				Required: true,
				Validators: []validator.String{
					stringvalidator.RegexMatches(mcpClientNameRegexp,
						"must be ASCII without spaces or hyphens and must not start with a digit"),
				},
			},
			"endpoint_slug": schema.StringAttribute{
				MarkdownDescription: "URL-safe slug the client is served under at `/mcp/<slug>`. Derived from `name` when " +
					"not set. Cannot be changed after creation.",
				Optional: true,
				Computed: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
					stringplanmodifier.RequiresReplaceIfConfigured(),
				},
			},
			"connection_type": schema.StringAttribute{
				MarkdownDescription: "How Bifrost connects to the server: `http` (streamable HTTP), `sse` or `stdio`. " +
					"Changing it forces a new resource.",
				Required: true,
				Validators: []validator.String{
					stringvalidator.OneOf("http", "sse", "stdio"),
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"connection_string": schema.StringAttribute{
				MarkdownDescription: "Server URL for `http` and `sse` connections. Accepts an `env.VAR_NAME` reference. " +
					"Changing it forces a new resource.",
				Optional: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"stdio_config": schema.SingleNestedAttribute{
				MarkdownDescription: "Command Bifrost runs for a `stdio` connection. The command must exist in the Bifrost " +
					"runtime. Changing it forces a new resource.",
				Optional: true,
				PlanModifiers: []planmodifier.Object{
					objectplanmodifier.RequiresReplace(),
				},
				Attributes: map[string]schema.Attribute{
					"command": schema.StringAttribute{
						MarkdownDescription: "Executable to run.",
						Required:            true,
					},
					"args": schema.ListAttribute{
						MarkdownDescription: "Command arguments.",
						Optional:            true,
						ElementType:         types.StringType,
					},
					"envs": schema.ListAttribute{
						MarkdownDescription: "Names of environment variables the command needs.",
						Optional:            true,
						ElementType:         types.StringType,
					},
				},
			},
			"tls_config": schema.SingleNestedAttribute{
				MarkdownDescription: "TLS options for `http` and `sse` connections.",
				Optional:            true,
				Attributes: map[string]schema.Attribute{
					"insecure_skip_verify": schema.BoolAttribute{
						MarkdownDescription: "Skip TLS certificate verification. Development only.",
						Optional:            true,
						Computed:            true,
						Default:             booldefault.StaticBool(false),
					},
					"ca_cert_pem": schema.StringAttribute{
						MarkdownDescription: "PEM-encoded CA certificate to trust. Bifrost returns it redacted, so the " +
							"configured value is kept in state.",
						Optional:  true,
						Sensitive: true,
					},
				},
			},
			"auth_type": schema.StringAttribute{
				MarkdownDescription: "Authentication type: `headers` (send `headers` to the server) or `none`. " +
					"Defaults to `headers`. Changing it forces a new resource.",
				Optional: true,
				Computed: true,
				Default:  stringdefault.StaticString("headers"),
				Validators: []validator.String{
					stringvalidator.OneOf("none", "headers"),
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"headers": schema.MapAttribute{
				MarkdownDescription: "Headers Bifrost sends to the server, e.g. an API key. Values accept `env.VAR_NAME` " +
					"references. Bifrost returns header values redacted, so the configured values are kept in state; " +
					"headers added or removed outside Terraform, and values whose redacted form no longer matches, show " +
					"as drift.",
				Optional:    true,
				Sensitive:   true,
				ElementType: types.StringType,
			},
			"tools_to_execute": toolListAttribute("Tools Bifrost may call on this server. `[\"*\"]` allows all; " +
				"`[]` (the default) allows none."),
			"tools_to_auto_execute": toolListAttribute("Tools Bifrost runs without asking for approval. Must be a " +
				"subset of `tools_to_execute`; `[\"*\"]` means all allowed tools. Defaults to `[]`."),
			"allowed_extra_headers": toolListAttribute("Request headers callers may forward to this server. " +
				"`[\"*\"]` allows all. Defaults to `[]`."),
			"tool_pricing": schema.MapAttribute{
				MarkdownDescription: "Cost per execution, keyed by tool name. Defaults to `{}`.",
				Optional:            true,
				Computed:            true,
				ElementType:         types.Float64Type,
				Default:             mapdefault.StaticValue(types.MapValueMust(types.Float64Type, map[string]attr.Value{})),
			},
			"allow_by_default": schema.BoolAttribute{
				MarkdownDescription: "Let every virtual key without its own `mcp_configs` entry for this client use all " +
					"of its tools. Defaults to `false`.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
			},
			"disabled": schema.BoolAttribute{
				MarkdownDescription: "Disconnect the client and stop its workers while keeping its configuration. " +
					"Defaults to `false`.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
			},
			"is_code_mode_client": schema.BoolAttribute{
				MarkdownDescription: "Expose the client's tools through Bifrost code mode. Defaults to `false`.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
			},
			"is_ping_available": schema.BoolAttribute{
				MarkdownDescription: "Whether the server supports MCP ping for health checks; when `false` Bifrost " +
					"lists tools instead. Defaults to `true`.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(true),
			},
			"needs_session_stickiness": schema.BoolAttribute{
				MarkdownDescription: "For `http` connections, keep one persistent connection shared by all callers " +
					"instead of connecting per call. `sse` and `stdio` are always persistent. Bifrost's default " +
					"(per call) applies when not set.",
				Optional: true,
				Computed: true,
				PlanModifiers: []planmodifier.Bool{
					boolplanmodifier.UseStateForUnknown(),
				},
			},
			"tool_sync_interval": schema.Int64Attribute{
				MarkdownDescription: "Minutes between tool list refreshes. `0` (the default) uses the global setting.",
				Optional:            true,
				Computed:            true,
				Default:             int64default.StaticInt64(0),
			},
			"tool_execution_timeout": schema.Int64Attribute{
				MarkdownDescription: "Tool execution timeout in seconds. `0` (the default) uses the global setting.",
				Optional:            true,
				Computed:            true,
				Default:             int64default.StaticInt64(0),
			},
			"max_instructions_length": schema.Int64Attribute{
				MarkdownDescription: "Cap in bytes on the server instructions forwarded to models. `0` (the default) " +
					"uses the global setting.",
				Optional: true,
				Computed: true,
				Default:  int64default.StaticInt64(0),
			},
		},
	}
}

func (r *MCPClientResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var connType, connString types.String
	var stdio, tls types.Object
	var tools, autoTools types.List
	for p, target := range map[string]any{
		"connection_type": &connType, "connection_string": &connString,
		"stdio_config": &stdio, "tls_config": &tls,
		"tools_to_execute": &tools, "tools_to_auto_execute": &autoTools,
	} {
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root(p), target)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}

	if !tools.IsUnknown() && len(tools.Elements()) == 0 &&
		!autoTools.IsNull() && !autoTools.IsUnknown() && len(autoTools.Elements()) > 0 {
		resp.Diagnostics.AddAttributeError(path.Root("tools_to_auto_execute"), "Invalid tools_to_auto_execute",
			"tools_to_auto_execute must be a subset of tools_to_execute, which allows no tools.")
	}

	if connType.IsUnknown() || connType.IsNull() {
		return
	}
	if connType.ValueString() == "stdio" {
		if stdio.IsNull() {
			resp.Diagnostics.AddAttributeError(path.Root("stdio_config"), "Missing stdio_config",
				"stdio_config is required when connection_type is \"stdio\".")
		}
		if !connString.IsNull() {
			resp.Diagnostics.AddAttributeError(path.Root("connection_string"), "Unexpected connection_string",
				"connection_string applies to http and sse connections only.")
		}
		if !tls.IsNull() {
			resp.Diagnostics.AddAttributeError(path.Root("tls_config"), "Unexpected tls_config",
				"tls_config applies to http and sse connections only.")
		}
		return
	}
	if connString.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("connection_string"), "Missing connection_string",
			"connection_string is required when connection_type is \"http\" or \"sse\".")
	}
	if !stdio.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("stdio_config"), "Unexpected stdio_config",
			"stdio_config applies to stdio connections only.")
	}
}

func (r *MCPClientResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *MCPClientResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan MCPClientResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := uuid.NewString()
	tflog.Debug(ctx, "creating Bifrost MCP client", map[string]any{"name": plan.Name.ValueString(), "id": id})

	if err := r.client.CreateMCPClient(ctx, mcpModelToCreateRequest(plan, id)); err != nil {
		if bifrostclient.IsConflict(err) {
			resp.Diagnostics.AddError("MCP client already exists",
				fmt.Sprintf("An MCP client named %q (or with the same endpoint slug) already exists in Bifrost. "+
					"Import it with: terraform import <address> %s", plan.Name.ValueString(), plan.Name.ValueString()))
			return
		}
		resp.Diagnostics.AddError("Error creating MCP client", err.Error())
		return
	}

	// Bifrost (v2.3.0) does not store `disabled` or `tool_pricing` on create.
	if plan.Disabled.ValueBool() || len(plan.ToolPricing) > 0 {
		if err := r.client.UpdateMCPClient(ctx, id, mcpModelToUpdateRequest(plan)); err != nil {
			resp.Diagnostics.AddError("Error updating MCP client after create", err.Error())
			return
		}
	}

	newState, err := r.readBack(ctx, id, &plan)
	if err != nil {
		resp.Diagnostics.AddError("Error reading MCP client after create", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, newState)...)
}

func (r *MCPClientResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state MCPClientResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	apiResp, err := r.client.GetMCPClient(ctx, state.ID.ValueString())
	if err != nil {
		if bifrostclient.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading MCP client", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, mcpResponseToModel(apiResp, &state))...)
}

func (r *MCPClientResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan MCPClientResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := plan.ID.ValueString()

	if err := r.client.UpdateMCPClient(ctx, id, mcpModelToUpdateRequest(plan)); err != nil {
		resp.Diagnostics.AddError("Error updating MCP client", err.Error())
		return
	}
	newState, err := r.readBack(ctx, id, &plan)
	if err != nil {
		resp.Diagnostics.AddError("Error reading MCP client after update", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, newState)...)
}

func (r *MCPClientResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state MCPClientResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteMCPClient(ctx, state.ID.ValueString()); err != nil && !bifrostclient.IsNotFound(err) {
		resp.Diagnostics.AddError("Error deleting MCP client", err.Error())
	}
}

// ImportState accepts the client ID or the client name.
func (r *MCPClientResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	apiResp, err := r.client.GetMCPClient(ctx, req.ID)
	if bifrostclient.IsNotFound(err) {
		apiResp, err = r.client.FindMCPClientByName(ctx, req.ID)
	}
	if err != nil {
		resp.Diagnostics.AddError("Error importing MCP client", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), apiResp.ID)...)
}

func (r *MCPClientResource) readBack(ctx context.Context, id string, prior *MCPClientResourceModel) (*MCPClientResourceModel, error) {
	apiResp, err := r.client.GetMCPClient(ctx, id)
	if err != nil {
		return nil, err
	}
	return mcpResponseToModel(apiResp, prior), nil
}

// ── Conversion helpers ────────────────────────────────────────────────────────

func mcpModelToUpdateRequest(m MCPClientResourceModel) bifrostclient.MCPClientUpdateRequest {
	req := bifrostclient.MCPClientUpdateRequest{
		Name:                  m.Name.ValueString(),
		Disabled:              m.Disabled.ValueBool(),
		AllowByDefault:        m.AllowByDefault.ValueBool(),
		IsCodeModeClient:      m.IsCodeModeClient.ValueBool(),
		IsPingAvailable:       m.IsPingAvailable.ValueBool(),
		ToolSyncInterval:      m.ToolSyncInterval.ValueInt64(),
		ToolExecutionTimeout:  m.ToolExecutionTimeout.ValueInt64(),
		MaxInstructionsLength: m.MaxInstructionsLength.ValueInt64(),
		Headers:               map[string]string{},
		AllowedExtraHeaders:   stringValues(m.AllowedExtraHeaders),
		ToolPricing:           map[string]float64{},
		ToolsToExecute:        stringValues(m.ToolsToExecute),
		ToolsToAutoExecute:    stringValues(m.ToolsToAutoExecute),
	}
	if !m.NeedsSessionStickiness.IsNull() && !m.NeedsSessionStickiness.IsUnknown() {
		req.NeedsSessionStickiness = m.NeedsSessionStickiness.ValueBoolPointer()
	}
	for k, v := range m.Headers {
		req.Headers[k] = v.ValueString()
	}
	for k, v := range m.ToolPricing {
		req.ToolPricing[k] = v.ValueFloat64()
	}
	// An omitted tls_config keeps the stored one, so a removed block is sent
	// empty to clear it.
	if m.ConnectionType.ValueString() != "stdio" {
		req.TLSConfig = &bifrostclient.MCPTLSConfig{}
		if m.TLSConfig != nil {
			req.TLSConfig.InsecureSkipVerify = m.TLSConfig.InsecureSkipVerify.ValueBool()
			req.TLSConfig.CACertPEM = m.TLSConfig.CACertPEM.ValueString()
		}
	}
	return req
}

func mcpModelToCreateRequest(m MCPClientResourceModel, id string) bifrostclient.MCPClientCreateRequest {
	req := bifrostclient.MCPClientCreateRequest{
		MCPClientUpdateRequest: mcpModelToUpdateRequest(m),
		ClientID:               id,
		ConnectionType:         m.ConnectionType.ValueString(),
		ConnectionString:       m.ConnectionString.ValueString(),
		AuthType:               m.AuthType.ValueString(),
	}
	if !m.EndpointSlug.IsUnknown() {
		req.EndpointSlug = m.EndpointSlug.ValueString()
	}
	if m.TLSConfig == nil {
		req.TLSConfig = nil
	}
	if m.StdioConfig != nil {
		req.StdioConfig = &schemas.MCPStdioConfig{
			Command: m.StdioConfig.Command.ValueString(),
			Args:    stringValues(m.StdioConfig.Args),
			Envs:    stringValues(m.StdioConfig.Envs),
		}
	}
	return req
}

func stringValues(vs []types.String) []string {
	out := make([]string, 0, len(vs))
	for _, v := range vs {
		out = append(out, v.ValueString())
	}
	return out
}

// mcpResponseToModel maps an MCP client read from Bifrost to state. Bifrost
// redacts header values and the CA certificate, so those come from prior.
func mcpResponseToModel(c *schemas.MCPClientConfig, prior *MCPClientResourceModel) *MCPClientResourceModel {
	if prior == nil {
		prior = &MCPClientResourceModel{}
	}
	m := &MCPClientResourceModel{
		ID:                     types.StringValue(c.ID),
		Name:                   types.StringValue(c.Name),
		EndpointSlug:           types.StringValue(c.EndpointSlug),
		ConnectionType:         types.StringValue(string(c.ConnectionType)),
		ConnectionString:       types.StringNull(),
		AuthType:               types.StringValue(string(c.AuthType)),
		Headers:                apiToHeaders(c.Headers, prior.Headers),
		ToolsToExecute:         apiToStringList(c.ToolsToExecute),
		ToolsToAutoExecute:     apiToStringList(c.ToolsToAutoExecute),
		AllowedExtraHeaders:    apiToStringList(c.AllowedExtraHeaders),
		ToolPricing:            map[string]types.Float64{},
		AllowByDefault:         types.BoolValue(c.AllowByDefault),
		Disabled:               types.BoolValue(c.Disabled),
		IsCodeModeClient:       types.BoolValue(c.IsCodeModeClient),
		IsPingAvailable:        types.BoolValue(c.IsPingAvailable == nil || *c.IsPingAvailable),
		NeedsSessionStickiness: types.BoolPointerValue(c.NeedsSessionStickiness),
		ToolSyncInterval:       types.Int64Value(int64(c.ToolSyncInterval / time.Minute)),
		ToolExecutionTimeout:   types.Int64Value(int64(c.ToolExecutionTimeout / time.Second)),
		MaxInstructionsLength:  types.Int64Value(int64(c.MaxInstructionsLength)),
		TLSConfig:              apiToTLSConfig(c.TLSConfig, prior.TLSConfig),
	}
	if c.ConnectionString != nil {
		if c.ConnectionString.IsFromSecret() && !prior.ConnectionString.IsNull() {
			m.ConnectionString = prior.ConnectionString
		} else if v := c.ConnectionString.GetValue(); v != "" || c.ConnectionString.IsFromSecret() {
			m.ConnectionString = types.StringValue(v)
		}
	}
	if c.StdioConfig != nil {
		var priorArgs, priorEnvs []types.String
		if prior.StdioConfig != nil {
			priorArgs, priorEnvs = prior.StdioConfig.Args, prior.StdioConfig.Envs
		}
		m.StdioConfig = &MCPStdioConfigModel{
			Command: types.StringValue(c.StdioConfig.Command),
			Args:    nilIfEmpty(apiToStringList(c.StdioConfig.Args), priorArgs),
			Envs:    nilIfEmpty(apiToStringList(c.StdioConfig.Envs), priorEnvs),
		}
	}
	for k, v := range c.ToolPricing {
		m.ToolPricing[k] = types.Float64Value(v)
	}
	return m
}

// apiToStringList maps a list attribute that defaults to [] (empty, never null).
func apiToStringList(api []string) []types.String {
	out := make([]types.String, 0, len(api))
	for _, v := range api {
		out = append(out, types.StringValue(v))
	}
	return out
}

// nilIfEmpty keeps an optional list null when it is empty on the server and
// was not set before.
func nilIfEmpty(vs, prior []types.String) []types.String {
	if len(vs) == 0 && prior == nil {
		return nil
	}
	return vs
}

// redactSecret is Bifrost's redaction of a stored secret value.
func redactSecret(v string) string {
	return (&schemas.SecretVar{Val: v}).Redacted().Val
}

// apiToHeaders keeps the configured value of a header whose redacted form
// still matches the redacted value Bifrost returns. Headers added outside
// Terraform, or whose value changed, keep the redacted value so they show as
// drift; removed headers drop out.
func apiToHeaders(api map[string]schemas.SecretVar, prior map[string]types.String) map[string]types.String {
	if len(api) == 0 {
		if prior == nil {
			return nil
		}
		return map[string]types.String{}
	}
	out := make(map[string]types.String, len(api))
	for k, v := range api {
		p, ok := prior[k]
		if ok && !p.IsNull() && (v.IsFromSecret() || redactSecret(p.ValueString()) == v.GetValue()) {
			out[k] = p
			continue
		}
		out[k] = types.StringValue(v.GetValue())
	}
	return out
}

// apiToTLSConfig maps tls_config, treating an empty block on the server as
// unset. The CA certificate comes back redacted, so its value is kept from
// prior while the server still holds one.
func apiToTLSConfig(api *schemas.MCPTLSConfig, prior *MCPTLSConfigModel) *MCPTLSConfigModel {
	insecure := api != nil && api.InsecureSkipVerify
	hasCA := api != nil && api.CACertPEM != nil && (api.CACertPEM.GetValue() != "" || api.CACertPEM.IsFromSecret())
	if !insecure && !hasCA && prior == nil {
		return nil
	}
	m := &MCPTLSConfigModel{InsecureSkipVerify: types.BoolValue(insecure), CACertPEM: types.StringNull()}
	if hasCA {
		if prior != nil && !prior.CACertPEM.IsNull() {
			m.CACertPEM = prior.CACertPEM
		} else {
			m.CACertPEM = types.StringValue(api.CACertPEM.GetValue())
		}
	}
	return m
}
