package provider

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

var (
	_ resource.Resource                   = (*instanceResource)(nil)
	_ resource.ResourceWithConfigure      = (*instanceResource)(nil)
	_ resource.ResourceWithImportState    = (*instanceResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*instanceResource)(nil)
	_ resource.ResourceWithValidateConfig = (*instanceResource)(nil)
)

func NewInstanceResource() resource.Resource { return &instanceResource{} }

type instanceResource struct {
	client *Client
}

type instanceModel struct {
	ID             types.String `tfsdk:"id"`
	Name           types.String `tfsdk:"name"`
	Tier           types.String `tfsdk:"tier"`
	Cloud          types.String `tfsdk:"cloud"`
	Region         types.String `tfsdk:"region"`
	DataSizeGB     types.Int64  `tfsdk:"data_size_gb"`
	ThroughputMode types.String `tfsdk:"throughput_mode"`
	ReplicaCount   types.Int64  `tfsdk:"replica_count"`
	KividbVersion  types.String `tfsdk:"kividb_version"`
	AofEnabled     types.Bool   `tfsdk:"aof_enabled"`
	LuaEnabled     types.Bool   `tfsdk:"lua_enabled"`
	TLSEnabled     types.Bool   `tfsdk:"tls_enabled"`
	TLSOnly        types.Bool   `tfsdk:"tls_only"`

	Status         types.String `tfsdk:"status"`
	Endpoint       types.String `tfsdk:"endpoint"`
	PublicEndpoint types.String `tfsdk:"public_endpoint"`
	OrgID          types.String `tfsdk:"org_id"`

	CloudAccountID          types.String `tfsdk:"cloud_account_id"`
	CloudAccountName        types.String `tfsdk:"cloud_account_name"`
	PrivateEndpoint         types.String `tfsdk:"private_endpoint"`
	PrivateReadonlyEndpoint types.String `tfsdk:"private_readonly_endpoint"`
	PrivateReplicaEndpoints types.List   `tfsdk:"private_replica_endpoints"`

	RestoreFromSnapshotID    types.String `tfsdk:"restore_from_snapshot_id"`
	RestoreFromKdbSnapshotID types.String `tfsdk:"restore_from_kdb_snapshot_id"`

	WaitForReady types.Bool `tfsdk:"wait_for_ready"`

	FreeTier       types.Bool   `tfsdk:"free_tier"`
	ShardCount     types.Int64  `tfsdk:"shard_count"`
	ReserveMonths  types.Int64  `tfsdk:"reserve_months"`
	ReplicationTLS types.Bool   `tfsdk:"replication_tls"`
	ClientCertMode types.String `tfsdk:"client_cert_mode"`
	ClientCaPem    types.String `tfsdk:"client_ca_pem"`
}

func (r *instanceResource) Metadata(_ context.Context, req resource.MetadataRequest, res *resource.MetadataResponse) {
	res.TypeName = req.ProviderTypeName + "_instance"
}

func (r *instanceResource) Schema(_ context.Context, _ resource.SchemaRequest, res *resource.SchemaResponse) {
	res.Schema = schema.Schema{
		MarkdownDescription: `A KiviDB Cloud database.

### What can change without rebuilding

KiviDB changes a running database through a small set of separate operations,
and this resource mirrors them exactly. An attribute is updated in place only
where the API has an operation for it:

| Attribute | How it changes |
|---|---|
| ` + "`name`" + ` | renamed in place |
| ` + "`data_size_gb`, `throughput_mode`" + ` | resized in place |
| ` + "`replica_count`" + ` | scaled in place, 1-3 |
| ` + "`tier`" + ` | upgraded in place |
| ` + "`kividb_version`, `lua_enabled`, `tls_enabled`, `replication_tls`, `client_cert_mode`, `client_ca_pem`" + ` | applied by a rolling restart |
| ` + "`tls_only`" + ` | changed in place, without a restart |
| ` + "`cloud`, `region`, `cloud_account_id`, `aof_enabled`, `free_tier`, `shard_count`" + ` | **replaces the database** |
| ` + "`restore_from_snapshot_id`, `restore_from_kdb_snapshot_id`" + ` | **replaces the database** when changed to a different snapshot |

The last rows are the important ones. There is no operation that moves a
database between clouds or regions, or that turns append-only persistence on
after the fact, so Terraform will plan a destroy and create for those. That is
shown in the plan rather than discovered afterwards -- and because it destroys
data, it is worth reading a plan that mentions it.

### Creating a database from a snapshot

Set ` + "`restore_from_snapshot_id`" + ` (a disk snapshot) or
` + "`restore_from_kdb_snapshot_id`" + ` (a KDB snapshot) to create the database
with that snapshot's data. A snapshot is restored only where it lives: the same
cloud, region and cloud account. Leave ` + "`cloud_account_id`" + ` unset and the
database is placed in the snapshot's account; set it, and it must be that
account. When the snapshot's id is known at plan time the provider checks this
in the plan, otherwise the API refuses a mismatch at apply.

### Free tier

Set ` + "`free_tier = true`" + ` for the free database: one per organization owner,
on AWS only, in ` + "`us-east-1`, `eu-central-1`, `ap-south-1`, `ap-northeast-1` or `af-south-1`" + `.
It is always an Essentials database of 1 GB with no replicas, Lua, TLS or
append-only persistence, so the plan refuses any other value for those rather
than creating something different from the configuration. Upgrading it to a
paid database is done in the console; here, changing ` + "`free_tier`" + ` replaces it.

### Encryption between nodes, and client certificates

` + "`replication_tls`" + ` encrypts replication between a database's own nodes with its
TLS certificate. ` + "`client_cert_mode`" + ` asks clients on the TLS port for a
certificate signed by ` + "`client_ca_pem`" + `: ` + "`optional`" + ` checks one when it is
offered, ` + "`required`" + ` refuses a client without one, and needs ` + "`tls_only`" + ` so
the plaintext port cannot be used to get round it. Both need ` + "`tls_enabled`" + `,
are applied by the same rolling restart as an engine change, and are not
available on sharded databases yet. On a new database they are applied once it
is running, by a second restart a minute or two after it is created.`,

		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The instance's id.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},

			"name": schema.StringAttribute{
				Optional: true,
				Computed: true,
				MarkdownDescription: "Hostname-safe name, unique across KiviDB. " +
					"Generated if omitted; changing it renames the database in place.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},

			"tier": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "`essentials`, `pro` or `scale`. Upgrading is done in place.",
				Validators: []validator.String{
					stringvalidator.OneOf("essentials", "pro", "scale"),
				},
			},

			// Nothing in the API moves a database between clouds or regions, so
			// saying so in the schema is the difference between a plan that
			// shows a rebuild and an apply that silently does nothing.
			//
			// The validator turns a typo into a plan-time error. It is not the
			// gate on what is sellable: that is decided in one place on the
			// server, which refuses an unavailable cloud or region at apply with
			// a message saying why. A narrower list here would be a second gate
			// that only a provider release can change.
			"cloud": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "`aws`, `azure` or `gcp` (Google Cloud). **Changing this replaces the database.**",
				Validators:          []validator.String{stringvalidator.OneOf("aws", "azure", "gcp")},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"region": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "A region of the chosen cloud, e.g. `us-east-1` (AWS), `swedencentral` (Azure) or `us-central1` (Google Cloud). **Changing this replaces the database.**",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},

			"data_size_gb": schema.Int64Attribute{
				Required:            true,
				MarkdownDescription: "Logical data size in GB. Resized in place.",
				Validators:          []validator.Int64{int64validator.AtLeast(1)},
			},
			"throughput_mode": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("standard"),
				MarkdownDescription: "`standard` or `high`. Changed in place.",
				Validators:          []validator.String{stringvalidator.OneOf("standard", "high")},
			},

			"replica_count": schema.Int64Attribute{
				Optional: true,
				Computed: true,
				Default:  int64default.StaticInt64(0),
				MarkdownDescription: "Read replicas. `0` at creation for a single node; " +
					"scaling afterwards accepts 1-3. Going back to `0` is not a scaling " +
					"operation and is refused -- see the error for what to do instead.",
				Validators: []validator.Int64{int64validator.Between(0, 3)},
			},

			"kividb_version": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Oldest engine version to run, e.g. `1.2.1`. KiviDB Cloud supports the latest patch of each supported release and moves a database on an older patch to it in its maintenance window; a database already on a newer release than this keeps it, so the plan shows no change. Set a newer version to upgrade. Applied by a rolling restart, replicas first.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown(), versionFloorModifier{}},
			},
			"lua_enabled": schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
				MarkdownDescription: "Lua scripting. Applied by a rolling restart.",
			},
			"tls_enabled": schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
				MarkdownDescription: "Serve TLS alongside plaintext. Applied by a rolling restart.",
			},

			// No static default: the API decides this from the tier. It keeps
			// append-only persistence on for every paid database whatever is sent,
			// and off for the free tier, so a default of true planned a free
			// database that could never match its own read-back.
			"aof_enabled": schema.BoolAttribute{
				Optional: true,
				Computed: true,
				MarkdownDescription: "Append-only persistence. Always on for a paid database and off for the " +
					"free tier: the API decides it, so leave it unset. Setting it to the other value is " +
					"refused at plan. **Changing this replaces the database.**",
				PlanModifiers: []planmodifier.Bool{aofFollowsTier(), boolplanmodifier.RequiresReplace()},
			},
			// Changed in place through the network route, which is where the API
			// keeps it: TLS-only is which port the allowlist is open on, so it
			// takes effect when the firewall is written, with no restart.
			"tls_only": schema.BoolAttribute{
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
				MarkdownDescription: "Refuse plaintext connections: the allowlist is open on the TLS port (6380) " +
					"only. Needs `tls_enabled`. Changed in place, without a restart.",
			},

			"wait_for_ready": schema.BoolAttribute{
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(true),
				MarkdownDescription: "Wait for the database to finish provisioning before the apply " +
					"completes. On by default, because anything that depends on `endpoint` needs one " +
					"that answers. Set to `false` to return as soon as the work is accepted. A new database that sets " +
					"`replication_tls` or `client_cert_mode` is waited for regardless: those are applied once it runs.",
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},

			"free_tier": schema.BoolAttribute{
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
				MarkdownDescription: "Create the free database: AWS only, 1 GB, Essentials, no replicas. One per " +
					"organization owner, across every organization they own. See \"The free tier\" above for what " +
					"it fixes. **Changing this replaces the database.**",
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.RequiresReplace()},
			},
			"shard_count": schema.Int64Attribute{
				Optional: true,
				Computed: true,
				Default:  int64default.StaticInt64(1),
				MarkdownDescription: "Shards. `1` is an ordinary database. Above 1, `data_size_gb` and " +
					"`replica_count` are per shard, and the database needs `reserve_months` of at least 1. " +
					"Sharded databases are offered in the regions that can build them (AWS us-east-1 and " +
					"us-west-2 at launch); elsewhere, or for an arrangement larger than the region can take, " +
					"the API refuses with the reason. **Changing this replaces the database.**",
				Validators:    []validator.Int64{int64validator.Between(1, 64)},
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"reserve_months": schema.Int64Attribute{
				Optional: true,
				Computed: true,
				Default:  int64default.StaticInt64(0),
				MarkdownDescription: "Months of credit (0-12) to set aside for this database when it is created, " +
					"as checkout's \"Reserve credits\" does: databases launched later cannot spend it, and if the " +
					"rest of the balance runs out, databases without a reservation are stopped first. A sharded " +
					"database must reserve at least 1. Used only when the database is created: changing it " +
					"later does nothing (manage reservations afterwards with `kividb_credit_reservation`).",
				Validators: []validator.Int64{int64validator.Between(0, 12)},
			},
			"replication_tls": schema.BoolAttribute{
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
				MarkdownDescription: "Encrypt replication between this database's nodes, using its TLS " +
					"certificate. Needs `tls_enabled`; not available on sharded databases, which already " +
					"encrypt traffic between their nodes when TLS is on. Applied by a rolling restart.",
			},
			"client_cert_mode": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Default:  stringdefault.StaticString("off"),
				MarkdownDescription: "Client certificates (mutual TLS) on the TLS port: `off`, `optional` " +
					"(checked when a client offers one) or `required` (a client without one is refused). " +
					"Anything but `off` needs `tls_enabled` and `client_ca_pem`; `required` also needs " +
					"`tls_only`. Applied by a rolling restart.",
				Validators: []validator.String{stringvalidator.OneOf("off", "optional", "required")},
			},
			"client_ca_pem": schema.StringAttribute{
				Optional: true,
				Computed: true,
				MarkdownDescription: "The CA certificate, or a bundle of up to 10, that signs your client " +
					"certificates, in PEM. Each must be a CA certificate valid today; a private key is refused. " +
					"Set it only with `client_cert_mode` `optional` or `required`: the API discards it when " +
					"the mode is `off`.",
				Validators:    []validator.String{stringvalidator.LengthAtMost(65536)},
				PlanModifiers: []planmodifier.String{caFollowsMode()},
			},

			"status":          schema.StringAttribute{Computed: true, MarkdownDescription: "Lifecycle status."},
			"endpoint":        schema.StringAttribute{Computed: true, MarkdownDescription: "Private endpoint."},
			"public_endpoint": schema.StringAttribute{Computed: true, MarkdownDescription: "Public endpoint, when one is exposed."},
			// UseStateForUnknown because a database does not move between
			// organizations. Without it every plan that changes anything shows
			// `org_id = "..." -> (known after apply)`, which is noise in the
			// one place a practitioner is supposed to be reading carefully.
			"org_id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Owning organization.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},

			// Bring your own cloud. Chosen at creation and never moved: there
			// is no operation that carries a database's volume from one
			// account to another.
			//
			// Computed as well as optional because a database made from a
			// snapshot inherits the snapshot's account when this is unset. For
			// any other new database, unset still means KiviDB's cloud, planned
			// as null; an existing database keeps the account it is in -- see
			// cloudAccountFromSnapshotOrState.
			"cloud_account_id": schema.StringAttribute{
				Optional: true,
				Computed: true,
				MarkdownDescription: "Run the database in your own cloud account: the id of an account " +
					"connected in the KiviDB console (see the `kividb_cloud_account` data source). " +
					"Omit it to run the database in KiviDB's cloud. Available on AWS, Azure and Google Cloud " +
					"(set `cloud` to the account's cloud). The account must be " +
					"verified and have the database's region enabled. With `restore_from_snapshot_id` or " +
					"`restore_from_kdb_snapshot_id`, omitting it places the database in the snapshot's " +
					"account, and setting it to any other account is refused. " +
					"**Changing this to a different account replaces the database.** Removing it from the " +
					"configuration of a database that exists does not move the database: it stays in the " +
					"account it is in.",
				Validators: []validator.String{
					stringvalidator.RegexMatches(uuidPattern, "must be a cloud account id (a UUID)"),
				},
				PlanModifiers: []planmodifier.String{
					cloudAccountFromSnapshotOrState(),
					replaceWhenAccountChanges(),
				},
			},
			// Planned in ModifyPlan, where the final cloud_account_id is known.
			"cloud_account_name": schema.StringAttribute{
				Computed: true,
				MarkdownDescription: "The name of the cloud account in `cloud_account_id`, as the KiviDB " +
					"console shows it. Null for a database in KiviDB's cloud.",
			},

			// A new database made from a snapshot. Read only at creation: the
			// API keeps no record of which snapshot a database came from, so
			// these are kept from configuration rather than read back.
			"restore_from_snapshot_id": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "Create the database from this disk snapshot (see `kividb_disk_snapshot`). " +
					"The database must be in the snapshot's cloud, region and cloud account, and at least " +
					"as large as the snapshot needs; the API refuses anything else. Read only when the " +
					"database is created. **Changing it to a different snapshot replaces the database**; " +
					"removing it, or adding it to a database that already exists, changes nothing.",
				Validators: []validator.String{
					stringvalidator.RegexMatches(uuidPattern, "must be a disk snapshot id (a UUID)"),
					stringvalidator.ConflictsWith(path.MatchRoot("restore_from_kdb_snapshot_id")),
				},
				PlanModifiers: []planmodifier.String{replaceWhenSnapshotChanges()},
			},
			"restore_from_kdb_snapshot_id": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "Create the database seeded from this KDB snapshot (a `.kdb` export). " +
					"Same rule as `restore_from_snapshot_id`: the snapshot's cloud, region and cloud " +
					"account only. Read only when the database is created. **Changing it to a different " +
					"snapshot replaces the database**; removing it, or adding it to a database that " +
					"already exists, changes nothing.",
				Validators: []validator.String{
					stringvalidator.RegexMatches(uuidPattern, "must be a KDB snapshot id (a UUID)"),
				},
				PlanModifiers: []planmodifier.String{replaceWhenSnapshotChanges()},
			},
			// The private endpoints are derived from the name, the tier and
			// the replica count, so they are carried over from state exactly
			// when none of those change -- see useStateUnlessChanged.
			//
			// cloud_account_id is not among the inputs. It is computed, so an
			// unset one is still unknown while these modifiers run, and would
			// make every endpoint "(known after apply)" on every plan. Nothing
			// is lost: a different account replaces the database, Terraform
			// plans a replacement as a create, and a create has no state for
			// these to be carried over from.
			"private_endpoint": schema.StringAttribute{
				Computed: true,
				MarkdownDescription: "Hostname that resolves to the primary inside your own cloud " +
					"account's network. Set only when `cloud_account_id` is. No port: use the same " +
					"port as `endpoint`.",
				PlanModifiers: []planmodifier.String{useStateUnlessChanged("name")},
			},
			"private_readonly_endpoint": schema.StringAttribute{
				Computed: true,
				MarkdownDescription: "Hostname that spreads reads across the replicas, inside your own " +
					"cloud account's network. Pro databases in your own cloud account only.",
				PlanModifiers: []planmodifier.String{useStateUnlessChanged("name", "tier")},
			},
			"private_replica_endpoints": schema.ListAttribute{
				ElementType: types.StringType,
				Computed:    true,
				MarkdownDescription: "One hostname per replica, inside your own cloud account's network. " +
					"Pro databases in your own cloud account only; empty otherwise.",
				PlanModifiers: []planmodifier.List{
					useStateUnlessChanged("name", "tier", "replica_count"),
				},
			},
		},
	}
}

// uuidPattern accepts a UUID in either case. The API answers in lower case;
// applyInstance keeps the configured spelling so an upper-case id in a file
// does not plan a replacement on every refresh.
var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func (r *instanceResource) Configure(_ context.Context, req resource.ConfigureRequest, res *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*Client)
	if !ok {
		res.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("got %T", req.ProviderData))
		return
	}
	r.client = client
}

func (r *instanceResource) Create(ctx context.Context, req resource.CreateRequest, res *resource.CreateResponse) {
	var plan instanceModel
	res.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if res.Diagnostics.HasError() {
		return
	}

	create := CreateInstanceRequest{
		Tier:           plan.Tier.ValueString(),
		Cloud:          plan.Cloud.ValueString(),
		Region:         plan.Region.ValueString(),
		DataSizeGB:     plan.DataSizeGB.ValueInt64(),
		ThroughputMode: plan.ThroughputMode.ValueString(),
		ReplicaCount:   plan.ReplicaCount.ValueInt64(),
	}
	if !plan.Name.IsNull() && !plan.Name.IsUnknown() {
		v := plan.Name.ValueString()
		create.Name = &v
	}
	if !plan.KividbVersion.IsNull() && !plan.KividbVersion.IsUnknown() {
		v := plan.KividbVersion.ValueString()
		create.KividbVersion = &v
	}
	create.AofEnabled = boolPtr(plan.AofEnabled)
	if plan.FreeTier.ValueBool() {
		v := true
		create.FreeTier = &v
	}
	if n := plan.ShardCount.ValueInt64(); n > 1 {
		create.ShardCount = &n
	}
	if n := plan.ReserveMonths.ValueInt64(); n > 0 {
		create.ReserveMonths = &n
	}
	create.LuaEnabled = boolPtr(plan.LuaEnabled)
	create.TLSEnabled = boolPtr(plan.TLSEnabled)
	create.TLSOnly = boolPtr(plan.TLSOnly)
	// Unknown here means "the snapshot's account, whichever it is": the plan
	// could not look it up, and omitting the field asks the API for exactly
	// that.
	if !plan.CloudAccountID.IsNull() && !plan.CloudAccountID.IsUnknown() {
		v := strings.ToLower(plan.CloudAccountID.ValueString())
		create.CloudAccountID = &v
	}
	if v := plan.RestoreFromSnapshotID.ValueString(); v != "" {
		v = strings.ToLower(v)
		create.RestoreFromSnapshotID = &v
	}
	if v := plan.RestoreFromKdbSnapshotID.ValueString(); v != "" {
		v = strings.ToLower(v)
		create.RestoreFromKdbSnapshotID = &v
	}

	// A key derived from the plan, not a fresh random one: Terraform retries a
	// failed apply with the same plan, and the point is that the retry is
	// recognised as the same request rather than creating a second database.
	idemKey := idempotencyKeyFor(plan)

	id, err := r.client.CreateInstance(ctx, create, idemKey)
	if err != nil {
		res.Diagnostics.AddError("Could not create the database", explain(err))
		return
	}
	tflog.Info(ctx, "kividb instance created", map[string]any{"id": id})

	inst, err := r.settle(ctx, id, plan.WaitForReady.ValueBool())
	if err != nil {
		// The database exists, so it has to be written to state before the error
		// is returned -- otherwise a timeout leaves an orphan Terraform has
		// forgotten and the customer is still paying for.
		//
		// Written from what was actually read, not from the plan. The plan still
		// holds unknowns for every computed attribute, and Terraform cannot
		// persist an unknown: it stores an empty string instead, which is how
		// the next refresh ended up asking for the instance with no id.
		if inst != nil {
			applyInstance(&plan, inst)
		} else {
			plan.ID = types.StringValue(id)
			nullUnknownComputed(&plan)
		}
		res.Diagnostics.Append(res.State.Set(ctx, &plan)...)
		res.Diagnostics.AddError("The database was created but did not become ready", explain(err))
		return
	}

	// What was asked for, before the read-back overwrites it.
	wanted := plan
	applyInstance(&plan, inst)

	// Encrypted replication and client certificates are not create options:
	// the API applies them to a running database, through the same restart as
	// an engine change. So a new database that asks for either gets it now.
	inst, err = r.applyNodeSecurityAfterCreate(ctx, &wanted, inst)
	if inst != nil {
		// Compared against the configured CA, so the same certificates written
		// differently are kept as written.
		plan.ClientCaPem = wanted.ClientCaPem
	}
	if err != nil {
		if inst != nil {
			applyInstance(&plan, inst)
		}
		res.Diagnostics.Append(res.State.Set(ctx, &plan)...)
		res.Diagnostics.AddError("The database was created but its TLS settings were not applied", explain(err))
		return
	}
	applyInstance(&plan, inst)
	keepVersionFloorOnCreate(&plan, wanted.KividbVersion)
	res.Diagnostics.Append(res.State.Set(ctx, &plan)...)
}

func (r *instanceResource) Read(ctx context.Context, req resource.ReadRequest, res *resource.ReadResponse) {
	var state instanceModel
	res.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if res.Diagnostics.HasError() {
		return
	}

	id := state.ID.ValueString()

	if id == "" {
		// State written by an older, broken apply. There is nothing to refresh
		// and asking the API for an empty id is a 500, so drop it and let the
		// next plan create the resource properly.
		res.State.RemoveResource(ctx)
		return
	}

	inst, err := r.client.GetInstance(ctx, id)
	if err != nil {
		if apiErr, ok := err.(*APIError); ok && apiErr.IsNotFound() {
			// Deleted elsewhere. Removing it from state lets the next plan
			// recreate it, which is what Terraform is for.
			res.State.RemoveResource(ctx)
			return
		}
		res.Diagnostics.AddError("Could not read the database", explain(err))
		return
	}

	applyInstance(&state, inst)
	res.Diagnostics.Append(res.State.Set(ctx, &state)...)
}

// Update decomposes the diff into the operations KiviDB actually has.
//
// This is the part worth reading. The API deliberately has no "update the
// instance" endpoint -- it has a rename, a resize, a replica scale, a tier
// upgrade and a binary upgrade, each with its own refusals. Collapsing them into
// one PATCH here would mean reimplementing those refusals in the provider and
// getting them subtly wrong; instead each changed attribute is routed to the
// operation that owns it, and anything with no operation was already marked
// RequiresReplace in the schema, so it never reaches this function.
func (r *instanceResource) Update(ctx context.Context, req resource.UpdateRequest, res *resource.UpdateResponse) {
	var plan, state instanceModel
	res.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	res.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if res.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()

	/*
	 * Each step below waits for the one before it to finish.
	 *
	 * KiviDB has no "update the instance" endpoint -- it has a rename, a
	 * resize, a replica scale, a tier upgrade and a binary upgrade, and most of
	 * them refuse an instance that is not settled. Issued back to back, the
	 * first one moves the database to `scaling` or `modifying` and the next is
	 * refused by the server.
	 *
	 * Found by changing replica_count and tls_enabled in one apply against
	 * production. The scale was accepted, the engine change that followed a
	 * moment later came back "Instance must be running or stopped to upgrade the
	 * engine", and the apply failed having applied half of what was planned --
	 * with the practitioner left to work out which half.
	 *
	 * `settled` is called before each step after the first that did something,
	 * so a single-change apply is exactly as fast as it was.
	 */
	didSomething := false
	settled := func() bool {
		if !didSomething {
			return true
		}
		if _, err := r.settle(ctx, id, true); err != nil {
			res.Diagnostics.AddError(
				"The database did not settle between changes",
				"An earlier part of this change was applied and the database did not come back to rest, "+
					"so the rest was not attempted: "+explain(err),
			)
			return false
		}
		return true
	}

	// settledWith waits for an engine change to land, not only for the status to
	// come back: the network route reads tls_enabled from the database row, and
	// TLS-only is refused until the change that turns TLS on is in it.
	settledWith := func(br BinaryRequest) bool {
		want := func(i *Instance) error {
			if br.TLSEnabled != nil && i.TLSEnabled != *br.TLSEnabled {
				return fmt.Errorf("tls_enabled is still %t, not %t", i.TLSEnabled, *br.TLSEnabled)
			}
			if br.ClientCertMode != nil && i.clientCertMode() != *br.ClientCertMode {
				return fmt.Errorf("client_cert_mode is still %s, not %s", i.clientCertMode(), *br.ClientCertMode)
			}
			return nil
		}
		if _, err := r.settleUntil(ctx, id, true, want); err != nil {
			res.Diagnostics.AddError("The database did not settle between changes",
				"An earlier part of this change was applied and the database did not come back to rest, "+
					"so the rest was not attempted: "+explain(err))
			return false
		}
		return true
	}

	if !plan.Name.Equal(state.Name) && !plan.Name.IsUnknown() {
		if err := r.client.Rename(ctx, id, plan.Name.ValueString()); err != nil {
			res.Diagnostics.AddError("Could not rename the database", explain(err))
			return
		}
		didSomething = true
	}

	// One call for both, because the server takes them together and applying
	// them separately would restart the database twice.
	if !plan.DataSizeGB.Equal(state.DataSizeGB) || !plan.ThroughputMode.Equal(state.ThroughputMode) {
		if !settled() {
			return
		}
		var rr ResizeRequest
		if !plan.DataSizeGB.Equal(state.DataSizeGB) {
			v := plan.DataSizeGB.ValueInt64()
			rr.DataSizeGB = &v
		}
		if !plan.ThroughputMode.Equal(state.ThroughputMode) {
			v := plan.ThroughputMode.ValueString()
			rr.ThroughputMode = &v
		}
		if err := r.client.Resize(ctx, id, rr); err != nil {
			res.Diagnostics.AddError("Could not resize the database", explain(err))
			return
		}
		didSomething = true
	}

	// Set when the tier change already carried the replica count, so the scale
	// below does not repeat it. Upgrading queues work that takes minutes, and a
	// second call made while it is still running is refused -- the database is
	// not Pro yet, which is exactly what the upgrade is busy fixing.
	replicasSetByUpgrade := false

	if !plan.Tier.Equal(state.Tier) {
		// Pro is the only tier this endpoint reaches, and it needs the replica
		// count to bring up with it. Anything else is refused here rather than
		// sent, so the error names the tier instead of arriving as a 4xx about a
		// field the practitioner did not write.
		if plan.Tier.ValueString() != "pro" {
			res.Diagnostics.AddError(
				"Cannot change to that tier",
				"An existing database can only be upgraded to `pro`. Moving to `"+
					plan.Tier.ValueString()+"` is not something the API can do in place.",
			)
			return
		}
		// Default to one replica when the configuration does not say: Pro is
		// replicated by definition, and zero is not a shape it has.
		replicas := int64(1)
		if !plan.ReplicaCount.IsNull() && !plan.ReplicaCount.IsUnknown() && plan.ReplicaCount.ValueInt64() > 0 {
			replicas = plan.ReplicaCount.ValueInt64()
		}
		if !settled() {
			return
		}
		if err := r.client.UpgradeToPro(ctx, id, replicas); err != nil {
			res.Diagnostics.AddError("Could not change the tier", explain(err))
			return
		}
		didSomething = true
		replicasSetByUpgrade = true
	}

	if !replicasSetByUpgrade && !plan.ReplicaCount.Equal(state.ReplicaCount) {
		want := plan.ReplicaCount.ValueInt64()
		if want == 0 {
			// Said here rather than sent as a 400, because the useful answer is
			// what to do instead, and the provider is the only place that knows
			// the customer wrote `replica_count = 0` in a file.
			res.Diagnostics.AddError(
				"Replicas cannot be scaled to zero",
				"KiviDB scales replicas between 1 and 3. Removing replication entirely changes the "+
					"shape of the database rather than its size, so it is not an in-place operation. "+
					"Create a new database without replicas and migrate, or keep at least one replica.",
			)
			return
		}
		if !settled() {
			return
		}
		if err := r.client.ScaleReplicas(ctx, id, want); err != nil {
			res.Diagnostics.AddError("Could not scale replicas", explain(err))
			return
		}
		didSomething = true
	}

	/*
	 * TLS-only, and the engine change it is tangled with.
	 *
	 * tls_only is set through the network route, which refuses it while the
	 * database has no TLS, and refuses turning it off while client certificates
	 * are required. The engine change, for its part, refuses requiring client
	 * certificates while the database is not TLS-only. So the order matters:
	 * TLS-only goes first when the database already allows it, otherwise
	 * between two engine changes -- the first bringing TLS up (or relaxing client
	 * certificates), the second carrying whatever needed TLS-only to be in
	 * place.
	 */
	tlsOnlyChanged := !plan.TLSOnly.Equal(state.TLSOnly) && !plan.TLSOnly.IsUnknown()
	wantTLSOnly := plan.TLSOnly.ValueBool()
	setTLSOnly := func() bool {
		if _, err := r.client.SetTLSOnly(ctx, id, wantTLSOnly); err != nil {
			res.Diagnostics.AddError("Could not change tls_only", explainNetwork(err))
			return false
		}
		didSomething = true
		tlsOnlyChanged = false
		return true
	}
	if tlsOnlyChanged {
		canNow := (wantTLSOnly && state.TLSEnabled.ValueBool()) ||
			(!wantTLSOnly && state.ClientCertMode.ValueString() != "required")
		if canNow {
			if !settled() || !setTLSOnly() {
				return
			}
		}
	}

	// Version, Lua and TLS travel together: one restart applies all three, so
	// sending them separately would restart the database up to three times.
	if !plan.KividbVersion.Equal(state.KividbVersion) ||
		!plan.LuaEnabled.Equal(state.LuaEnabled) ||
		!plan.TLSEnabled.Equal(state.TLSEnabled) ||
		nodeSecurityChanged(&plan, &state) {

		version := plan.KividbVersion.ValueString()
		if plan.KividbVersion.IsUnknown() || version == "" {
			// Only the flags changed. The endpoint requires a version, so the
			// one already running is what keeps this from being a downgrade.
			version = state.KividbVersion.ValueString()
		}
		if version == "" {
			res.Diagnostics.AddError(
				"Cannot change these settings without a version",
				"Lua and TLS are applied by the same restart that installs the engine binary, so "+
					"KiviDB needs to know which version to run. Set `kividb_version` explicitly.",
			)
			return
		}
		br := BinaryRequest{KividbVersion: version}
		if !plan.LuaEnabled.Equal(state.LuaEnabled) {
			br.LuaEnabled = boolPtr(plan.LuaEnabled)
		}
		if !plan.TLSEnabled.Equal(state.TLSEnabled) {
			br.TLSEnabled = boolPtr(plan.TLSEnabled)
		}
		br.binarySettingsFields = nodeSecurityRequest(&plan, &state)

		// What has to wait for TLS-only to change first.
		var later BinaryRequest
		if tlsOnlyChanged && wantTLSOnly && br.ClientCertMode != nil && *br.ClientCertMode == "required" {
			later = BinaryRequest{KividbVersion: version}
			later.ClientCertMode, later.ClientCaPem = br.ClientCertMode, br.ClientCaPem
			br.ClientCertMode, br.ClientCaPem = nil, nil
		}
		if tlsOnlyChanged && !wantTLSOnly && br.TLSEnabled != nil && !*br.TLSEnabled {
			later = BinaryRequest{KividbVersion: version, TLSEnabled: br.TLSEnabled}
			br.TLSEnabled = nil
		}

		if !settled() {
			return
		}
		if err := r.client.UpgradeBinary(ctx, id, br); err != nil {
			res.Diagnostics.AddError("Could not apply the engine change", explain(err))
			return
		}
		didSomething = true

		if tlsOnlyChanged {
			if !settledWith(br) || !setTLSOnly() {
				return
			}
		}
		if later != (BinaryRequest{}) {
			if !settled() {
				return
			}
			if err := r.client.UpgradeBinary(ctx, id, later); err != nil {
				res.Diagnostics.AddError("Could not apply the engine change", explain(err))
				return
			}
		}
	}
	if tlsOnlyChanged {
		// Nothing above could make it possible; the network route explains why.
		if !settled() || !setTLSOnly() {
			return
		}
	}

	inst, err := r.settleUntil(ctx, id, plan.WaitForReady.ValueBool(), wantedBy(&plan, &state))
	if err != nil {
		// State is written from what was read, not from the plan, before the
		// error is returned. The database exists and has some shape; recording
		// the shape that was asked for would leave state describing something
		// that is not there, and the next plan would then see no drift and
		// never try again.
		applyInstance(&state, inst)
		res.Diagnostics.Append(res.State.Set(ctx, &state)...)
		res.Diagnostics.AddError("The change was accepted but the database did not settle", explain(err))
		return
	}
	// The account's name is what the plan promised when it promised one: a
	// rename in the console between the plan's refresh and this read must not
	// fail the apply as an inconsistent result. The next refresh shows it.
	plannedName := plan.CloudAccountName
	applyInstance(&plan, inst)
	if !plannedName.IsUnknown() && !plannedName.IsNull() && !plan.CloudAccountName.IsNull() {
		plan.CloudAccountName = plannedName
	}
	res.Diagnostics.Append(res.State.Set(ctx, &plan)...)
}

func (r *instanceResource) Delete(ctx context.Context, req resource.DeleteRequest, res *resource.DeleteResponse) {
	var state instanceModel
	res.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if res.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteInstance(ctx, state.ID.ValueString()); err != nil {
		if apiErr, ok := err.(*APIError); ok && apiErr.IsNotFound() {
			return // Already gone; nothing to report.
		}
		res.Diagnostics.AddError("Could not delete the database", explain(err))
	}
}

func (r *instanceResource) ImportState(ctx context.Context, req resource.ImportStateRequest, res *resource.ImportStateResponse) {
	inst, err := r.client.GetInstance(ctx, req.ID)
	if err != nil {
		res.Diagnostics.AddError("Could not import that database", explain(err))
		return
	}
	var state instanceModel
	state.ID = types.StringValue(inst.ID)
	// Defaulted rather than read, because the API has no opinion about it: it
	// describes how this provider behaves, not how the database is configured.
	state.WaitForReady = types.BoolValue(true)
	// Create-time only, and not read back: an imported database reserved
	// nothing through this resource.
	state.ReserveMonths = types.Int64Value(0)
	applyInstance(&state, inst)
	res.Diagnostics.Append(res.State.Set(ctx, &state)...)
}

// settle waits for provisioning to finish, when asked to.
//
// Polling rather than holding a request open: creating a database queues work
// that takes minutes, and an HTTP request that waited that long would be killed
// by every load balancer between here and the control plane.
// Returns the last instance it saw even when it returns an error, so a caller
// can still write complete state for a database that exists but is not ready.
// Returning only the error is what left a half-created database in state with
// every computed attribute empty -- and the next plan then read
// `GET /instances/` with no id at all.
func (r *instanceResource) settle(ctx context.Context, id string, wait bool) (*Instance, error) {
	return r.settleUntil(ctx, id, wait, nil)
}

// settleUntil waits for the database to come to rest, and for `want` to hold.
//
// Waiting on the status alone is not enough. A change is queued, the status goes
// to "modifying" and comes back to "running" -- and whether the change actually
// landed is a separate question that the status does not answer. When the work
// behind it fails, the database settles at its old shape and reports itself
// healthy, because it is: it simply is not what was asked for.
//
// That produced the worst available failure. The provider wrote back what it
// read, which was honest, and Terraform compared that against the plan:
//
//	Error: Provider produced inconsistent result after apply
//	.data_size_gb: was cty.NumberIntVal(2), but now cty.NumberIntVal(1)
//	This is a bug in the provider, which should be reported in the provider's
//	own issue tracker.
//
// It was not a bug in the provider. A resize had been accepted and then dropped
// on the way to the node, and the practitioner was sent to the wrong issue
// tracker for a control-plane problem they could do nothing about from here.
//
// So `want` is polled alongside the status, on the same deadline: a change that
// is merely slow is waited for, and one that never arrives is reported as what
// it is, naming the field, what was asked for, and what the database says.
func (r *instanceResource) settleUntil(
	ctx context.Context,
	id string,
	wait bool,
	want func(*Instance) error,
) (*Instance, error) {
	inst, err := r.client.GetInstance(ctx, id)
	if err != nil {
		return nil, err
	}
	if !wait {
		return inst, nil
	}

	deadline := time.Now().Add(30 * time.Minute)
	for {
		atRest := false
		switch inst.Status {
		case "running", "stopped":
			atRest = true
		case "failed":
			return inst, fmt.Errorf("the database reported status %q", inst.Status)
		}

		// At rest and holding what was asked for: done. At rest but not holding
		// it: keep waiting, because the status settles before some changes land
		// and erroring on the first look would fail applies that were only slow.
		var unmet error
		if atRest {
			if want == nil {
				return inst, nil
			}
			if unmet = want(inst); unmet == nil {
				return inst, nil
			}
		}

		if time.Now().After(deadline) {
			if unmet != nil {
				return inst, fmt.Errorf(
					"the change was accepted but never took effect: %w. The database is healthy and "+
						"reports status %q, so the work behind the change did not reach it",
					unmet, inst.Status,
				)
			}
			return inst, fmt.Errorf("still %q after 30 minutes", inst.Status)
		}
		select {
		case <-ctx.Done():
			return inst, ctx.Err()
		case <-time.After(10 * time.Second):
		}
		next, err := r.client.GetInstance(ctx, id)
		if err != nil {
			return inst, err
		}
		inst = next
	}
}

// wantedBy builds the condition an update has to reach before it is finished.
//
// Only attributes the plan actually changed are checked. Checking everything
// would turn any server-side normalisation the practitioner never asked about
// into a failed apply.
func wantedBy(plan, state *instanceModel) func(*Instance) error {
	type expectation struct {
		field string
		want  string
		got   func(*Instance) string
	}
	var expected []expectation

	if !plan.DataSizeGB.Equal(state.DataSizeGB) && !plan.DataSizeGB.IsUnknown() {
		expected = append(expected, expectation{
			"data_size_gb", strconv.FormatInt(plan.DataSizeGB.ValueInt64(), 10),
			func(i *Instance) string { return strconv.FormatInt(i.DataSizeGB, 10) },
		})
	}
	if !plan.ThroughputMode.Equal(state.ThroughputMode) && !plan.ThroughputMode.IsUnknown() {
		expected = append(expected, expectation{
			"throughput_mode", plan.ThroughputMode.ValueString(),
			func(i *Instance) string { return i.ThroughputMode },
		})
	}
	if !plan.Tier.Equal(state.Tier) && !plan.Tier.IsUnknown() {
		expected = append(expected, expectation{
			"tier", plan.Tier.ValueString(),
			func(i *Instance) string { return i.Tier },
		})
	}
	if !plan.ReplicaCount.Equal(state.ReplicaCount) && !plan.ReplicaCount.IsUnknown() {
		expected = append(expected, expectation{
			"replica_count", strconv.FormatInt(plan.ReplicaCount.ValueInt64(), 10),
			func(i *Instance) string { return strconv.FormatInt(i.ReplicaCount, 10) },
		})
	}
	if !plan.Name.Equal(state.Name) && !plan.Name.IsUnknown() && !plan.Name.IsNull() {
		expected = append(expected, expectation{
			"name", plan.Name.ValueString(),
			func(i *Instance) string {
				if i.Name == nil {
					return ""
				}
				return *i.Name
			},
		})
	}

	if !plan.TLSOnly.Equal(state.TLSOnly) && !plan.TLSOnly.IsUnknown() {
		expected = append(expected, expectation{
			"tls_only", strconv.FormatBool(plan.TLSOnly.ValueBool()),
			func(i *Instance) string { return strconv.FormatBool(i.TLSOnly) },
		})
	}
	for _, e := range nodeSecurityExpectations(plan, state) {
		expected = append(expected, e)
	}

	if len(expected) == 0 {
		return nil
	}
	return func(i *Instance) error {
		for _, e := range expected {
			if got := e.got(i); got != e.want {
				return fmt.Errorf("%s is still %s, not %s", e.field, got, e.want)
			}
		}
		return nil
	}
}

func applyInstance(m *instanceModel, inst *Instance) {
	m.ID = types.StringValue(inst.ID)
	m.Tier = types.StringValue(inst.Tier)
	m.Cloud = types.StringValue(inst.Cloud)
	m.Region = types.StringValue(inst.Region)
	m.DataSizeGB = types.Int64Value(inst.DataSizeGB)
	m.ThroughputMode = types.StringValue(inst.ThroughputMode)
	m.ReplicaCount = types.Int64Value(inst.ReplicaCount)
	m.AofEnabled = types.BoolValue(inst.AofEnabled)
	m.LuaEnabled = types.BoolValue(inst.LuaEnabled)
	m.TLSEnabled = types.BoolValue(inst.TLSEnabled)
	m.TLSOnly = types.BoolValue(inst.TLSOnly)
	m.Status = types.StringValue(inst.Status)

	m.Name = stringOrNull(inst.Name)
	m.KividbVersion = stringOrNull(inst.KividbVersion)
	m.Endpoint = stringOrNull(inst.Endpoint)
	m.PublicEndpoint = stringOrNull(inst.PublicEndpoint)
	m.OrgID = stringOrNull(inst.OrgID)

	// Keep the configured spelling of the same id; see uuidPattern.
	if inst.CloudAccountID == nil || m.CloudAccountID.IsNull() || m.CloudAccountID.IsUnknown() ||
		!strings.EqualFold(m.CloudAccountID.ValueString(), *inst.CloudAccountID) {
		m.CloudAccountID = stringOrNull(inst.CloudAccountID)
	}
	m.CloudAccountName = stringOrNull(inst.CloudAccountName)
	m.PrivateEndpoint = stringOrNull(inst.PrivateEndpoint)
	m.PrivateReadonlyEndpoint = stringOrNull(inst.PrivateReadonlyEndpoint)
	m.PrivateReplicaEndpoints = stringList(inst.PrivateReplicaEndpoints)
	applyInstanceSettings(m, inst)
}

// nullUnknownComputed replaces the plan's unknowns with nulls, for the one path
// that writes state without having read the database back. Terraform refuses
// unknown values in state after an apply; the next refresh fills them in.
func nullUnknownComputed(m *instanceModel) {
	for _, s := range []*types.String{
		&m.Name, &m.KividbVersion, &m.Status, &m.Endpoint, &m.PublicEndpoint, &m.OrgID,
		&m.PrivateEndpoint, &m.PrivateReadonlyEndpoint, &m.CloudAccountID, &m.CloudAccountName,
		&m.ClientCaPem,
	} {
		if s.IsUnknown() {
			*s = types.StringNull()
		}
	}
	if m.PrivateReplicaEndpoints.IsUnknown() {
		m.PrivateReplicaEndpoints = types.ListNull(types.StringType)
	}
	if m.AofEnabled.IsUnknown() {
		m.AofEnabled = types.BoolNull()
	}
}

// stringList is never null: a database with no replica endpoints has an empty
// list, so the attribute reads the same after create, refresh and import and
// `length(...)` works without a null check.
func stringList(in []string) types.List {
	elems := make([]attr.Value, 0, len(in))
	for _, s := range in {
		elems = append(elems, types.StringValue(s))
	}
	return types.ListValueMust(types.StringType, elems)
}

func stringOrNull(s *string) types.String {
	if s == nil {
		return types.StringNull()
	}
	return types.StringValue(*s)
}

func boolPtr(b types.Bool) *bool {
	if b.IsNull() || b.IsUnknown() {
		return nil
	}
	v := b.ValueBool()
	return &v
}

// explain turns an API refusal into something actionable.
//
// The server writes its refusals for whoever holds the key, so they are used as
// given; only the ones that mean something specific in a Terraform context get
// extra words about what to do in the configuration.
func explain(err error) string {
	apiErr, ok := err.(*APIError)
	if !ok {
		return err.Error()
	}
	switch apiErr.Code {
	case "forbidden":
		return apiErr.Message + "\n\nMint a key with the admin role under Dashboard → API keys."
	case "free_tier_requires_a_user":
		return apiErr.Message + "\n\nFree-tier databases cannot be managed by Terraform; " +
			"they are one per person and are created from the console."
	case "insufficient_credits":
		return apiErr.Message + "\n\nAdd credits under Dashboard → Billing, then apply again."
	case "snapshot_account_mismatch", "snapshot_cloud_mismatch", "snapshot_region_mismatch":
		return apiErr.Message + "\n\n" + snapshotLockHint(apiErr)
	case "invalid_restore_snapshot":
		return apiErr.Message + "\n\nCheck the snapshot id, and that the snapshot has finished " +
			"(a `kividb_disk_snapshot` waits for that unless `wait_for_ready = false`)."
	default:
		return apiErr.Error()
	}
}

// idempotencyKeyFor derives a stable key from what is being created.
//
// Stable across a retry of the same plan, different for a genuinely different
// database. Using the name where there is one is what makes it stable: a random
// key would make every retry a new create, which is the failure this exists to
// prevent.
func idempotencyKeyFor(plan instanceModel) string {
	name := plan.Name.ValueString()
	if name == "" {
		name = "unnamed"
	}
	key := fmt.Sprintf("tf:%s:%s:%s:%s:%d",
		name,
		plan.Cloud.ValueString(),
		plan.Region.ValueString(),
		plan.Tier.ValueString(),
		plan.DataSizeGB.ValueInt64(),
	)
	// The same database in a different account is a different database. Only
	// appended when set, so keys for databases in KiviDB's cloud are unchanged.
	if v := plan.CloudAccountID.ValueString(); v != "" {
		key += ":" + strings.ToLower(v)
	}
	// Likewise the same database made from a different snapshot.
	if v := plan.RestoreFromSnapshotID.ValueString(); v != "" {
		key += ":disk:" + strings.ToLower(v)
	}
	if v := plan.RestoreFromKdbSnapshotID.ValueString(); v != "" {
		key += ":kdb:" + strings.ToLower(v)
	}
	return key
}
