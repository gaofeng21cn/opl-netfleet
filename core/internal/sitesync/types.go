package sitesync

import (
	"context"
	"encoding/json"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/subscriptions"
)

const DefaultCloudOrigin = "https://cloud.medopl.com"

// Config mirrors /etc/opl-netfleet/site-sync/config.json from legacy site-sync.
type Config struct {
	Enabled                  bool              `json:"enabled"`
	Origin                   string            `json:"origin"`
	SiteID                   string            `json:"site_id"`
	Name                     string            `json:"name,omitempty"`
	DeviceID                 string            `json:"device_id"`
	Token                    string            `json:"token"`
	AutoSections             bool              `json:"auto_sections"`
	Sections                 map[string]string `json:"sections"`
	ManagedSubscriptionsMode string            `json:"managed_subscriptions_mode,omitempty"`
}

// AppliedState tracks the last applied Cloud subscription and fleet policy revisions.
type AppliedState struct {
	Origin            string `json:"origin"`
	SiteID            string `json:"site_id"`
	Revision          int    `json:"revision"`
	PolicyRevision    int    `json:"policy_revision,omitempty"`
	RuleBundleVersion string `json:"rule_bundle_version,omitempty"`
}

type FleetPolicyEgress struct {
	DisplayName    string   `json:"display_name"`
	DisplayOrder   *int     `json:"display_order,omitempty"`
	Enabled        bool     `json:"enabled"`
	Mode           string   `json:"mode"`
	FallbackEgress *string  `json:"fallback_egress,omitempty"`
	AllowRegions   []string `json:"allow_regions,omitempty"`
	ExcludeRegions []string `json:"exclude_regions,omitempty"`
}
type FleetPolicyProbe struct {
	ID                   string `json:"id"`
	Label                string `json:"label,omitempty"`
	Service              string `json:"service"`
	Enabled              bool   `json:"enabled"`
	Mode                 string `json:"mode"`
	Kind                 string `json:"kind"`
	TimeoutMS            int    `json:"timeout_ms,omitempty"`
	URL                  string `json:"url,omitempty"`
	Method               string `json:"method,omitempty"`
	ExpectedStatus       any    `json:"expected_status,omitempty"`
	ExpectedBodyContains string `json:"expected_body_contains,omitempty"`
	RejectBodyContains   string `json:"reject_body_contains,omitempty"`
	Host                 string `json:"host,omitempty"`
	Port                 int    `json:"port,omitempty"`
	SNI                  string `json:"sni,omitempty"`
	VerifyCert           *bool  `json:"verify_cert,omitempty"`
}
type FleetPolicySafety struct {
	BlockProxyQUIC  bool    `json:"block_proxy_quic"`
	TailscaleBypass bool    `json:"tailscale_bypass"`
	DirectCDNOpt    *bool   `json:"direct_cdn_opt,omitempty"`
	RuleBundlePin   *string `json:"rule_bundle_pin,omitempty"`
}
type FleetPolicy struct {
	Revision         int                               `json:"revision"`
	UpdatedAt        string                            `json:"updated_at,omitempty"`
	Egresses         map[string]FleetPolicyEgress      `json:"egresses"`
	ServiceOverrides map[string]policy.ServiceOverride `json:"service_overrides,omitempty"`
	CustomServices   []policy.CustomService            `json:"custom_services,omitempty"`
	ServiceProbes    []FleetPolicyProbe                `json:"service_probes"`
	Safety           FleetPolicySafety                 `json:"safety"`
	RoutingRules     []policy.RoutingRule              `json:"routing_rules"`
	Automation       policy.Automation                 `json:"automation"`
}

// CommandReceipt records the execution outcome of a remote Cloud command.
type CommandReceipt struct {
	ID         string         `json:"id"`
	Kind       string         `json:"kind"`
	OK         bool           `json:"ok"`
	Error      string         `json:"error,omitempty"`
	Detail     map[string]any `json:"detail,omitempty"`
	FinishedAt string         `json:"finished_at"`
}

// RemoteCommand is a queued Cloud instruction returned by /api/v1/agent/heartbeat.
type RemoteCommand struct {
	ID             string         `json:"id"`
	Kind           string         `json:"kind"`
	Payload        map[string]any `json:"payload,omitempty"`
	CreatedAt      string         `json:"created_at,omitempty"`
	ConfigRevision int            `json:"config_revision,omitempty"`
}

// CloudSubscription is a decrypted subscription granted to this site by NetFleet Cloud.
type CloudSubscription struct {
	ID            string `json:"id"`
	Section       string `json:"section"`
	Name          string `json:"name"`
	Alias         string `json:"alias,omitempty"`
	URL           string `json:"url"`
	UserAgent     string `json:"user_agent,omitempty"`
	InfoURL       string `json:"info_url,omitempty"`
	QuotaResetDay *int   `json:"quota_reset_day,omitempty"`
	Role          string `json:"role,omitempty"`
}

// EnrollRequest enrolls or repairs this device against NetFleet Cloud.
// It supports headless Ed25519 grant tokens, OPL Cloud email+password discovery,
// and self-hosted direct login.
type EnrollRequest struct {
	Origin      string `json:"origin,omitempty"`
	CloudOrigin string `json:"cloud_origin,omitempty"`
	GrantToken  string `json:"grant_token,omitempty"`
	Email       string `json:"email,omitempty"`
	Password    string `json:"password,omitempty"`
	TOTPCode    string `json:"totp_code,omitempty"`
	SiteID      string `json:"site_id,omitempty"`
	Name        string `json:"name,omitempty"`
	DeviceClass string `json:"device_class,omitempty"`
}

// BindRequest binds a pre-provisioned site device token without interactive credentials.
type BindRequest struct {
	Origin       string            `json:"origin"`
	SiteID       string            `json:"site_id"`
	Name         string            `json:"name,omitempty"`
	DeviceToken  string            `json:"device_token"`
	AutoSections *bool             `json:"auto_sections,omitempty"`
	Sections     map[string]string `json:"sections,omitempty"`
}

// EnrollResult is returned after successful enrollment or binding (never exposes secrets).
type EnrollResult struct {
	Connected bool   `json:"connected"`
	Origin    string `json:"origin"`
	SiteID    string `json:"site_id"`
	Name      string `json:"name"`
	DeviceID  string `json:"device_id,omitempty"`
	Revision  int    `json:"revision"`
	Enrolled  string `json:"enrolled"`
}

// AdoptResult summarizes uploading local subscriptions into the user's Cloud pool.
type AdoptResult struct {
	AdoptedIDs []string       `json:"adopted_ids"`
	Revision   int            `json:"revision"`
	Status     StatusSnapshot `json:"status"`
}

// SyncResult describes the result of a single heartbeat/sync cycle.
type SyncResult struct {
	OK              bool   `json:"ok"`
	State           string `json:"state,omitempty"`
	Error           string `json:"error,omitempty"`
	DesiredRevision *int   `json:"desired_revision,omitempty"`
	AttemptedAt     int64  `json:"attempted_at,omitempty"`
}

// StatusSnapshot is the redacted local projection returned by /v1/cloud and netfleetd cloud status.
type StatusSnapshot struct {
	Configured               bool             `json:"configured"`
	Connected                bool             `json:"connected"`
	Origin                   string           `json:"origin,omitempty"`
	SiteID                   string           `json:"site_id,omitempty"`
	Name                     string           `json:"name,omitempty"`
	DeviceID                 string           `json:"device_id,omitempty"`
	Hostname                 string           `json:"hostname,omitempty"`
	AutoSections             bool             `json:"auto_sections,omitempty"`
	AppliedRevision          int              `json:"applied_revision"`
	AppliedPolicyRevision    int              `json:"applied_policy_revision"`
	DesiredPolicyRevision    *int             `json:"desired_policy_revision,omitempty"`
	DesiredRevision          *int             `json:"desired_revision,omitempty"`
	ManagedSubscriptionsMode string           `json:"managed_subscriptions_mode,omitempty"`
	LocalSubscriptionCount   int              `json:"local_subscription_count"`
	PollIntervalSeconds      int              `json:"poll_interval_seconds"`
	RecentReceipts           []CommandReceipt `json:"recent_receipts,omitempty"`
	LastAttemptedAt          *int64           `json:"last_attempted_at,omitempty"`
	LastOK                   *bool            `json:"last_ok,omitempty"`
	LastError                *string          `json:"last_error,omitempty"`
}

// CloudPolicyPatch captures policy updates dispatched from NetFleet Cloud.
type CloudPolicyPatch struct {
	ProviderRoles map[string]string    `json:"provider_roles,omitempty"`
	RoutingRules  []policy.RoutingRule `json:"routing_rules,omitempty"`
	Automation    map[string]any       `json:"automation,omitempty"`
}

// DeviceAdapter connects sitesync to the host platform runtime.
type DeviceAdapter interface {
	StatusSnapshot(ctx context.Context) map[string]any
	ConfigSnapshot(ctx context.Context) map[string]any
	ListSubscriptions() []subscriptions.Source
	TrafficTotals(ctx context.Context) (*reconciler.TrafficTotals, error)
	RecentEvents() []EventRecord
	SyncSubscriptions(ctx context.Context, sources []CloudSubscription, authoritative bool) error
	SelectExit(ctx context.Context, egressID, mode, regionID string) error
	ApplyCloudPolicy(ctx context.Context, patch CloudPolicyPatch) error
	ApplyFleetPolicy(ctx context.Context, fp FleetPolicy) error
	RefreshSubscriptions(ctx context.Context) error
	RunSelection(ctx context.Context) error
	SetMode(ctx context.Context, targetMode string) error
}

// ServiceCardAdapter is an optional extension implemented by DeviceAdapter hosts
// that support remote Service Card activation/trunk mutations from NetFleet Cloud.
type ServiceCardAdapter interface {
	SetServiceCard(ctx context.Context, id string, mut policy.ServiceCardMutation) error
}

// RuleBundleAdapter is an optional extension implemented by hosts that accept signed rule-bundle.v1 updates from Cloud.
type RuleBundleAdapter interface {
	ApplySignedRuleBundle(ctx context.Context, rawBundle []byte, sigUsign string, pinnedVersion *string, origin, bearerToken string) error
}

// SoftwareUpdateAdapter is an optional extension implemented by hosts that support remote OTA check and upgrade commands.
type SoftwareUpdateAdapter interface {
	CheckSoftwareUpdate(ctx context.Context) (map[string]any, error)
	ApplySoftwareUpdate(ctx context.Context, component, version string) (map[string]any, error)
}

// TrustedSSIDsAdapter is an optional extension implemented by hosts (such as Apple platforms)
// that merge trusted Wi-Fi bypass SSIDs returned by /api/v1/agent/policy into local on-demand rules.
type TrustedSSIDsAdapter interface {
	ApplyTrustedSSIDs(ctx context.Context, ssids []string) error
}

// EventRecord is a minimal event summary consumed by heartbeat event mapping.
type EventRecord struct {
	Action string `json:"action"`
	OK     *bool  `json:"ok,omitempty"`
	Detail any    `json:"detail,omitempty"`
}

// TrafficSample stores the previous cumulative traffic reading for bps calculation.
type TrafficSample struct {
	At            int64  `json:"at"`
	UploadBytes   *int64 `json:"upload_bytes,omitempty"`
	DownloadBytes *int64 `json:"download_bytes,omitempty"`
}

type receiptDisk struct {
	OK                    bool           `json:"ok"`
	State                 string         `json:"state,omitempty"`
	Error                 string         `json:"error,omitempty"`
	DesiredRevision       *int           `json:"desired_revision,omitempty"`
	DesiredPolicyRevision *int           `json:"desired_policy_revision,omitempty"`
	Traffic               *TrafficSample `json:"traffic,omitempty"`
	AttemptedAt           int64          `json:"attempted_at"`
}

type pollHintDisk struct {
	IntervalSeconds int   `json:"interval_seconds"`
	Until           int64 `json:"until"`
}

// HeartbeatPayload strictly matches cloud/src/heartbeat.ts validHeartbeat (schema v3).
type HeartbeatPayload struct {
	SiteID                   string                   `json:"site_id"`
	AppliedRevision          int                      `json:"applied_revision"`
	AppliedPolicyRevision    int                      `json:"applied_policy_revision,omitempty"`
	Mode                     string                   `json:"mode"`
	RouteUnits               []HeartbeatRouteUnit     `json:"route_units"`
	Services                 []HeartbeatService       `json:"services"`
	ServiceCards             []HeartbeatServiceCard   `json:"service_cards,omitempty"`
	Egresses                 []HeartbeatEgress        `json:"egresses"`
	BusinessGroups           []HeartbeatBusinessGroup `json:"business_groups"`
	Selection                HeartbeatSelection       `json:"selection"`
	Traffic                  map[string]int64         `json:"traffic"`
	Quotas                   []HeartbeatQuota         `json:"quotas,omitempty"`
	Recovery                 *bool                    `json:"recovery,omitempty"`
	Event                    string                   `json:"event,omitempty"`
	AvailableRegions         []AvailableRegion        `json:"available_regions,omitempty"`
	LocalSubscriptions       []LocalSubscriptionMeta  `json:"local_subscriptions,omitempty"`
	PolicySummary            *PolicySummary           `json:"policy_summary,omitempty"`
	CommandReceipts          []CommandReceipt         `json:"command_receipts,omitempty"`
	ManagedSubscriptionsMode string                   `json:"managed_subscriptions_mode,omitempty"`
	AppliedRuleBundleVersion string                   `json:"applied_rule_bundle_version,omitempty"`
	RuleBundleSource         string                   `json:"rule_bundle_source,omitempty"`
	DirectCDNDegradedPools   []string                 `json:"direct_cdn_degraded_pools,omitempty"`
	SoftwareVersion          string                   `json:"software_version,omitempty"`
	AvailableSoftwareVersion string                   `json:"available_software_version,omitempty"`
	UpgradeState             string                   `json:"upgrade_state,omitempty"`
}

type HeartbeatServiceCard struct {
	ID                string                  `json:"id"`
	DisplayName       string                  `json:"display_name,omitempty"`
	IsCustom          bool                    `json:"is_custom"`
	PresetTrunk       string                  `json:"preset_trunk"`
	BaseTrunk         string                  `json:"base_trunk"`
	TrunkCustomized   bool                    `json:"trunk_customized"`
	Activation        string                  `json:"activation"`
	Temporary         bool                    `json:"temporary"`
	ExpiresAt         *int64                  `json:"expires_at,omitempty"`
	RemainingSeconds  *int64                  `json:"remaining_seconds,omitempty"`
	EgressID          string                  `json:"egress_id,omitempty"`
	CardEgressID      string                  `json:"card_egress_id,omitempty"`
	SharedEgressID    string                  `json:"shared_egress_id,omitempty"`
	TargetMode        string                  `json:"target_mode"`
	ManualRegionID    string                  `json:"manual_region_id,omitempty"`
	SelectableRegions []string                `json:"selectable_regions,omitempty"`
	State             string                  `json:"state,omitempty"`
	DataPath          string                  `json:"data_path,omitempty"`
	SelectedEgressID  string                  `json:"selected_egress_id,omitempty"`
	ProviderID        string                  `json:"provider_id,omitempty"`
	ProviderName      string                  `json:"provider_name,omitempty"`
	RegionID          string                  `json:"region_id,omitempty"`
	RegionName        string                  `json:"region_name,omitempty"`
	NodeID            string                  `json:"node_id,omitempty"`
	NodeName          string                  `json:"node_name,omitempty"`
	RTTMS             *int                    `json:"rtt_ms,omitempty"`
	Qualification     *HeartbeatQualification `json:"qualification,omitempty"`
}

type HeartbeatQualification struct {
	State     string   `json:"state"`
	ProbeIDs  []string `json:"probe_ids,omitempty"`
	SampledAt any      `json:"sampled_at,omitempty"`
}

type HeartbeatRouteUnit struct {
	ID                  string                  `json:"id"`
	EgressID            string                  `json:"egress_id"`
	Name                string                  `json:"name,omitempty"`
	RequiredProbeIDs    []string                `json:"required_probe_ids,omitempty"`
	ServiceIDs          []string                `json:"service_ids,omitempty"`
	State               string                  `json:"state,omitempty"`
	DataPath            string                  `json:"data_path,omitempty"`
	SelectedGroup       string                  `json:"selected_group,omitempty"`
	SelectedLeaf        string                  `json:"selected_leaf,omitempty"`
	ProviderID          string                  `json:"provider_id,omitempty"`
	RegionID            string                  `json:"region_id,omitempty"`
	Role                string                  `json:"role,omitempty"`
	FallbackRouteUnitID string                  `json:"fallback_route_unit_id,omitempty"`
	Qualification       *HeartbeatQualification `json:"qualification,omitempty"`
}

type HeartbeatService struct {
	ID                  string                  `json:"id"`
	DisplayName         string                  `json:"display_name,omitempty"`
	BusinessGroup       string                  `json:"business_group,omitempty"`
	EgressID            string                  `json:"egress_id,omitempty"`
	FoldedToEgressID    string                  `json:"folded_to_egress_id,omitempty"`
	RouteUnitID         string                  `json:"route_unit_id,omitempty"`
	ProbeIDs            []string                `json:"probe_ids,omitempty"`
	State               string                  `json:"state,omitempty"`
	DataPath            string                  `json:"data_path,omitempty"`
	SelectedEgressID    string                  `json:"selected_egress_id,omitempty"`
	SelectedRouteUnitID string                  `json:"selected_route_unit_id,omitempty"`
	SelectedGroup       string                  `json:"selected_group,omitempty"`
	SelectedLeaf        string                  `json:"selected_leaf,omitempty"`
	ProviderID          string                  `json:"provider_id,omitempty"`
	RegionID            string                  `json:"region_id,omitempty"`
	Role                string                  `json:"role,omitempty"`
	Qualification       *HeartbeatQualification `json:"qualification,omitempty"`
	NodeID              string                  `json:"node_id,omitempty"`
	NodeName            string                  `json:"node_name,omitempty"`
	ProviderName        string                  `json:"provider_name,omitempty"`
	RegionName          string                  `json:"region_name,omitempty"`
	RTTMS               *int                    `json:"rtt_ms,omitempty"`
	Alive               *bool                   `json:"alive,omitempty"`
}

type HeartbeatEgress struct {
	ID                  string                  `json:"id"`
	DisplayName         string                  `json:"display_name,omitempty"`
	DisplayOrder        *int                    `json:"display_order,omitempty"`
	Mode                string                  `json:"mode,omitempty"`
	Enabled             *bool                   `json:"enabled,omitempty"`
	Temporary           *bool                   `json:"temporary,omitempty"`
	ExpiresAt           *int64                  `json:"expires_at,omitempty"`
	FallbackEgress      string                  `json:"fallback_egress,omitempty"`
	RouteUnitIDs        []string                `json:"route_unit_ids,omitempty"`
	DefaultRouteUnitID  string                  `json:"default_route_unit_id,omitempty"`
	State               string                  `json:"state,omitempty"`
	DataPath            string                  `json:"data_path,omitempty"`
	SelectedEgressID    string                  `json:"selected_egress_id,omitempty"`
	SelectedRouteUnitID string                  `json:"selected_route_unit_id,omitempty"`
	SelectedGroup       string                  `json:"selected_group,omitempty"`
	SelectedLeaf        string                  `json:"selected_leaf,omitempty"`
	ProviderID          string                  `json:"provider_id,omitempty"`
	RegionID            string                  `json:"region_id,omitempty"`
	Role                string                  `json:"role,omitempty"`
	UserMode            string                  `json:"user_mode,omitempty"`
	ManualRegionID      string                  `json:"manual_region_id,omitempty"`
	AutomationPaused    *bool                   `json:"automation_paused,omitempty"`
	SelectableRegions   []string                `json:"selectable_regions,omitempty"`
	Qualification       *HeartbeatQualification `json:"qualification,omitempty"`
	NodeID              string                  `json:"node_id,omitempty"`
	NodeName            string                  `json:"node_name,omitempty"`
	ProviderName        string                  `json:"provider_name,omitempty"`
	RegionName          string                  `json:"region_name,omitempty"`
	RTTMS               *int                    `json:"rtt_ms,omitempty"`
	Alive               *bool                   `json:"alive,omitempty"`
}

type HeartbeatBusinessGroup struct {
	ID           string   `json:"id"`
	DisplayName  string   `json:"display_name,omitempty"`
	DisplayOrder *int     `json:"display_order,omitempty"`
	ServiceIDs   []string `json:"service_ids,omitempty"`
}

type HeartbeatSelection struct {
	AutomaticEgressIDs []string `json:"automatic_egress_ids,omitempty"`
	PausedEgressIDs    []string `json:"paused_egress_ids,omitempty"`
	AutomationPaused   *bool    `json:"automation_paused,omitempty"`
}

type HeartbeatQuota struct {
	Provider       string `json:"provider"`
	ProviderName   string `json:"provider_name,omitempty"`
	RemainingBytes *int64 `json:"remaining_bytes,omitempty"`
	TotalBytes     *int64 `json:"total_bytes,omitempty"`
}

type AvailableRegion struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	AvailableCount *int   `json:"available_count,omitempty"`
}

type LocalSubscriptionMeta struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Alias         string `json:"alias,omitempty"`
	DisplayName   string `json:"display_name,omitempty"`
	UserAgent     string `json:"user_agent,omitempty"`
	QuotaResetDay *int   `json:"quota_reset_day,omitempty"`
	HasURL        bool   `json:"has_url"`
	NodeCount     *int   `json:"node_count,omitempty"`
}

type PolicySummaryProvider struct {
	ID          string `json:"id"`
	Section     string `json:"section"`
	DisplayName string `json:"display_name,omitempty"`
	Enabled     bool   `json:"enabled"`
	Role        string `json:"role"`
	Billing     string `json:"billing"`
}

type PolicySummaryEgress struct {
	ID             string   `json:"id"`
	DisplayName    string   `json:"display_name"`
	Enabled        bool     `json:"enabled"`
	Mode           string   `json:"mode"`
	RegionIDs      []string `json:"region_ids"`
	FallbackEgress string   `json:"fallback_egress,omitempty"`
	AllowRegions   []string `json:"allow_regions,omitempty"`
	ExcludeRegions []string `json:"exclude_regions,omitempty"`
}

type PolicySummaryService struct {
	ID            string   `json:"id"`
	DisplayName   string   `json:"display_name,omitempty"`
	BusinessGroup string   `json:"business_group,omitempty"`
	EgressID      string   `json:"egress_id,omitempty"`
	RouteUnitID   string   `json:"route_unit_id,omitempty"`
	ProbeIDs      []string `json:"probe_ids,omitempty"`
}

type PolicySummaryBusinessGroup struct {
	ID           string   `json:"id"`
	DisplayName  string   `json:"display_name"`
	DisplayOrder *int     `json:"display_order,omitempty"`
	ServiceIDs   []string `json:"service_ids"`
}

type PolicySummaryRoutingRule struct {
	Kind   string `json:"kind"`
	Value  string `json:"value"`
	Target string `json:"target,omitempty"`
	Egress string `json:"egress,omitempty"`
}

type PolicySummaryAutomation struct {
	Enabled                            bool  `json:"enabled"`
	SelectionIntervalSeconds           int   `json:"selection_interval_seconds"`
	SubscriptionRefreshEnabled         bool  `json:"subscription_refresh_enabled"`
	SubscriptionRefreshIntervalSeconds int   `json:"subscription_refresh_interval_seconds"`
	AutomationPaused                   *bool `json:"automation_paused,omitempty"`
}

type PolicySummary struct {
	Revision         string                            `json:"revision"`
	Providers        []PolicySummaryProvider           `json:"providers"`
	Egresses         []PolicySummaryEgress             `json:"egresses"`
	Services         []PolicySummaryService            `json:"services"`
	BusinessGroups   []PolicySummaryBusinessGroup      `json:"business_groups"`
	ServiceOverrides map[string]policy.ServiceOverride `json:"service_overrides,omitempty"`
	CustomServices   []policy.CustomService            `json:"custom_services,omitempty"`
	RoutingRules     []PolicySummaryRoutingRule        `json:"routing_rules"`
	Automation       PolicySummaryAutomation           `json:"automation"`
	Safety           *FleetPolicySafety                `json:"safety,omitempty"`
	ServiceProbes    []FleetPolicyProbe                `json:"service_probes,omitempty"`
}

type heartbeatResponse struct {
	OK                       bool            `json:"ok"`
	DesiredRevision          int             `json:"desired_revision"`
	DesiredPolicyRevision    int             `json:"desired_policy_revision"`
	DesiredRuleBundleVersion string          `json:"desired_rule_bundle_version,omitempty"`
	ConfigRevision           int             `json:"config_revision"`
	ServerTime               string          `json:"server_time"`
	PollIntervalSeconds      int             `json:"poll_interval_seconds"`
	PendingCommands          []RemoteCommand `json:"pending_commands"`
	Error                    string          `json:"error"`
}

type agentRuleBundleResponse struct {
	OK             bool   `json:"ok"`
	BundleVersion  string `json:"bundle_version"`
	BundleJSON     string `json:"bundle_json"`
	SignatureUsign string `json:"signature_usign"`
	SHA256         string `json:"sha256"`
	Error          string `json:"error,omitempty"`
}

type agentPolicyResponse struct {
	Revision     int          `json:"revision"`
	Policy       *FleetPolicy `json:"policy"`
	TrustedSSIDs []string     `json:"trusted_ssids,omitempty"`
}

type agentSubscriptionsPayload struct {
	Revision      int               `json:"revision"`
	Authoritative bool              `json:"authoritative"`
	Subscriptions []json.RawMessage `json:"subscriptions"`
	Error         string            `json:"error,omitempty"`
}
