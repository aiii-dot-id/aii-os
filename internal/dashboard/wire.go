package dashboard

import (
	"encoding/json"
	"github.com/aiii-dot-id/aii-os/internal/conversation"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/interaction"
	"github.com/aiii-dot-id/aii-os/internal/limits"
	"github.com/aiii-dot-id/aii-os/internal/llm"
)

type OverlayEvent struct {
	Path      string `json:"path"`
	Outcome   string `json:"outcome"`
	DecidedAt string `json:"decided_at"`
}

type HistoryTurn struct {
	Role    string `json:"role"`
	Content string `json:"content"`

	VoiceRef string `json:"voice_ref,omitempty"`
	Note     string `json:"note,omitempty"`
}

type ToolState struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Enabled     bool   `json:"enabled"`

	Plugin string `json:"plugin,omitempty"`
}

type BeliefItem struct {
	ID            string   `json:"id"`
	Statement     string   `json:"statement"`
	Ring          int      `json:"ring"`
	Status        string   `json:"status"`
	EvidenceCount int      `json:"evidence_count"`
	Confidence    *float64 `json:"confidence"`

	ChangedAt string `json:"changed_at,omitempty"`
}

type IntentionItem struct {
	ID        string `json:"id"`
	Statement string `json:"statement"`
	State     string `json:"state"`
}

type ExperienceItem struct {
	ID               string `json:"id"`
	Content          string `json:"content"`
	Category         string `json:"category"`
	CreatedAt        string `json:"created_at"`
	Provenance       string `json:"provenance,omitempty"`
	Unmetabolized    bool   `json:"unmetabolized,omitempty"`
	CreatedSeq       string `json:"created_seq,omitempty"`
	OperatorVerbatim bool   `json:"operator_verbatim,omitempty"`
}

type IdentityState struct {
	Beliefs     []BeliefItem     `json:"beliefs"`
	Intentions  []IntentionItem  `json:"intentions"`
	Experiences []ExperienceItem `json:"experiences"`
	Synthesis   string           `json:"synthesis"`
	Brief       string           `json:"brief"`

	Note          *OperatorNote    `json:"note,omitempty"`
	Charter       string           `json:"charter"`
	Approval      *CharterApproval `json:"approval,omitempty"`
	TrustLevel    string           `json:"trust_level"`
	AutonomyLevel string           `json:"autonomy_level"`

	Relationships []RelationshipItem `json:"relationships,omitempty"`

	Meaning *MeaningState `json:"meaning,omitempty"`

	Retired     []RetiredBeliefItem `json:"retired"`
	RetiredMore int                 `json:"retired_more"`
}

type RetiredBeliefItem struct {
	ID         string           `json:"id"`
	Statement  string           `json:"statement"`
	RetiredAt  string           `json:"retired_at"`
	ReplacedBy *ReplacementItem `json:"replaced_by,omitempty"`
}

type ReplacementItem struct {
	ID        string `json:"id"`
	Statement string `json:"statement"`
	Retired   bool   `json:"retired,omitempty"`
}

type OperatorNote struct {
	Text         string        `json:"text"`
	WrittenAt    string        `json:"written_at"`
	Claims       []NoteClaim   `json:"claims"`
	Unchecked    int           `json:"unchecked"`
	NotSucceeded []NoteNotDone `json:"not_succeeded"`

	NotSucceededUnread string `json:"not_succeeded_unread,omitempty"`

	NotSucceededMore int `json:"not_succeeded_more,omitempty"`

	NotSucceededBeyond bool `json:"not_succeeded_beyond,omitempty"`

	WindowFrom  string `json:"window_from,omitempty"`
	WindowUntil string `json:"window_until,omitempty"`
}

type NoteClaim struct {
	Sentence string   `json:"sentence"`
	Entries  []string `json:"entries"`
	Outcomes []string `json:"outcomes"`
}

type NoteNotDone struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Outcome string `json:"outcome"`
	Summary string `json:"summary"`
	At      string `json:"at"`
}

type BeliefTrail struct {
	Belief       TrailBelief    `json:"belief"`
	Origins      []TrailLink    `json:"origins"`
	Contradicts  []TrailLink    `json:"contradicts"`
	Supersedes   []TrailLink    `json:"supersedes"`
	SupersededBy *TrailLink     `json:"superseded_by"`
	Truncated    TrailTruncated `json:"truncated"`
}

type TrailTruncated struct {
	Origins     bool `json:"origins"`
	Contradicts bool `json:"contradicts"`
	Supersedes  bool `json:"supersedes"`
}

type TrailBelief struct {
	ID            string   `json:"id"`
	Statement     string   `json:"statement"`
	Ring          int      `json:"ring"`
	Confidence    *float64 `json:"confidence"`
	EvidenceCount int      `json:"evidence_count"`
	Archived      bool     `json:"archived"`
	HeldSince     string   `json:"held_since"`
	LastSeq       int64    `json:"last_seq"`

	Recall *float64 `json:"recall"`

	RecallCount *int64 `json:"recall_count"`

	RecalledAt *string `json:"recalled_at"`

	Fading bool `json:"fading"`
}

type TrailLink struct {
	EdgeType   string   `json:"edge_type"`
	Strength   *float64 `json:"strength"`
	CreatedSeq int64    `json:"created_seq"`
	CreatedAt  string   `json:"created_at"`
	Kind       string   `json:"kind"`
	ID         string   `json:"id"`
	Text       string   `json:"text"`
	Provenance string   `json:"provenance,omitempty"`

	Turn *string `json:"turn"`
}

type MeaningState struct {
	Source      string `json:"source,omitempty"`
	Plugin      string `json:"plugin,omitempty"`
	Unavailable string `json:"unavailable,omitempty"`
	Why         string `json:"why,omitempty"`

	Choice        string   `json:"choice,omitempty"`
	Plugins       []string `json:"plugins,omitempty"`
	ProviderModel bool     `json:"provider_model,omitempty"`

	Question string `json:"question,omitempty"`

	Changes []MeaningChange `json:"changes,omitempty"`

	Waiting bool `json:"waiting,omitempty"`

	SetAside    int    `json:"set_aside,omitempty"`
	SetAsideWhy string `json:"set_aside_why,omitempty"`

	Basis string  `json:"basis,omitempty"`
	Floor float64 `json:"floor,omitempty"`

	Tells       bool `json:"tells,omitempty"`
	HandedChars int  `json:"handed_chars,omitempty"`

	Coverage []MeaningCoverage `json:"coverage,omitempty"`

	LastPass *MeaningPass `json:"last_pass,omitempty"`
}

type MeaningChange struct {
	Choice  string `json:"choice"`
	Dropped int64  `json:"dropped"`
	ToEmbed int64  `json:"to_embed"`
	SentTo  string `json:"sent_to,omitempty"`
}

type MeaningCoverage struct {
	Store    string `json:"store"`
	Rows     int64  `json:"rows"`
	Embedded int64  `json:"embedded"`

	Beyond         int64 `json:"beyond,omitempty"`
	BeyondEmbedded int64 `json:"beyond_embedded,omitempty"`

	Partial int64 `json:"partial,omitempty"`
	Untold  int64 `json:"untold,omitempty"`
}

type MeaningPass struct {
	At       string `json:"at"`
	Embedded int    `json:"embedded"`
	Stopped  string `json:"stopped,omitempty"`
}

type RelationshipItem struct {
	ID       string           `json:"id"`
	Name     string           `json:"name"`
	Role     string           `json:"role"`
	Charter  string           `json:"charter"`
	Approval *CharterApproval `json:"approval,omitempty"`
	Record   uint64           `json:"record"`
}

type CharterApproval struct {
	State   string `json:"state"`
	Excerpt string `json:"excerpt,omitempty"`
	Chars   int    `json:"chars,omitempty"`
	Turn    uint64 `json:"turn,omitempty"`
	SaidAt  string `json:"said_at,omitempty"`
	Record  uint64 `json:"record,omitempty"`
	Error   string `json:"error,omitempty"`
}

type LLMConfigState struct {
	Provider         string `json:"provider"`
	Model            string `json:"model"`
	ResolvedProvider string `json:"resolved_provider"`
	ResolvedModel    string `json:"resolved_model"`

	AnsweringProvider string `json:"answering_provider,omitempty"`
	AnsweringModel    string `json:"answering_model,omitempty"`

	Failover []FailoverChoiceState `json:"failover,omitempty"`

	Answered       bool `json:"answered,omitempty"`
	TimeoutSeconds int  `json:"timeout_seconds"`

	RefusedRetryMaxSeconds int `json:"refused_retry_max_seconds"`
	RefusedRetryMaxDefault int `json:"refused_retry_max_default"`

	Retries          int `json:"retries,omitempty"`
	RetryBackoffMS   int `json:"retry_backoff_ms,omitempty"`
	ModelListTimeout int `json:"model_list_timeout_seconds,omitempty"`
	ModelListCache   int `json:"model_list_cache_seconds,omitempty"`

	ProbeTimeoutSeconds int    `json:"probe_timeout_seconds"`
	Endpoint            string `json:"endpoint"`
	APIKeyMasked        string `json:"api_key_masked"`
	ThinkingBudget      int    `json:"thinking_budget"`
	ContextLength       int    `json:"context_length"`

	PromptBudget       int    `json:"prompt_budget"`
	PromptBudgetSource string `json:"prompt_budget_source"`
	ReasoningEffort    string `json:"reasoning_effort"`

	EffortPlan string `json:"effort_plan"`

	EffortModel string `json:"effort_model,omitempty"`

	ImagesShown string `json:"images_shown,omitempty"`

	ImageMaxBytes  int64 `json:"image_max_bytes,omitempty"`
	ImagesMaxBytes int64 `json:"images_max_bytes,omitempty"`
	ImageMaxSide   int   `json:"image_max_side,omitempty"`
	ImagesMaxCount int   `json:"images_max_count,omitempty"`

	Capabilities *ModelCapabilities `json:"capabilities,omitempty"`

	ThinkingApplies bool `json:"thinking_applies"`
	MaxOutputTokens int  `json:"max_output_tokens"`

	EffortChoice *EffortChoice `json:"effort_choice,omitempty"`
	Error        string        `json:"error,omitempty"`
}

type FailoverChoiceState struct {
	Provider string `json:"provider"`
	Model    string `json:"model,omitempty"`
	Problem  string `json:"problem,omitempty"`
}

type EffortChoice struct {
	Levels  []string `json:"levels"`
	Checked []string `json:"checked,omitempty"`
	InForce string   `json:"in_force"`
}

type WitnessConfigState struct {
	URL                string `json:"url"`
	IntervalEvents     int    `json:"interval_events"`
	PlatformPubkeyPath string `json:"platform_pubkey_path"`
	TLSSPKISHA256      string `json:"tls_spki_sha256"`

	RequestBytesMax    int64  `json:"request_bytes_max,omitempty"`
	RequestBytesUsual  int64  `json:"request_bytes_usual"`
	RequestBytesUnread string `json:"request_bytes_unread,omitempty"`
}

type GenesisConfigState struct {
	ServerURL    string `json:"server_url"`
	FirewallURL  string `json:"firewall_url"`
	BootstrapURL string `json:"bootstrap_url"`
}

type PromptConfigState struct {
	MaxTokens          int `json:"max_tokens"`
	RecentTurns        int `json:"recent_turns"`
	MaxToolResultChars int `json:"max_tool_result_chars"`

	Ring3MaxChars             int `json:"ring3_max_chars,omitempty"`
	SurfacingMaxChars         int `json:"surfacing_max_chars,omitempty"`
	OperatorBeliefsMaxChars   int `json:"operator_beliefs_max_chars,omitempty"`
	SelfModelMaxTokens        int `json:"self_model_max_tokens,omitempty"`
	Ring2EvidenceMaxChars     int `json:"ring2_evidence_max_chars,omitempty"`
	CharterMaxTokens          int `json:"charter_max_tokens,omitempty"`
	DreamConversationMaxChars int `json:"dream_conversation_max_chars,omitempty"`
	TensionsMaxChars          int `json:"tensions_max_chars,omitempty"`
	BriefMaxChars             int `json:"brief_max_chars,omitempty"`

	AlarmFirings int `json:"alarm_firings,omitempty"`

	StandingMaxChars int `json:"standing_max_chars,omitempty"`
	PlaybookMaxBytes int `json:"playbook_max_bytes,omitempty"`

	ExcerptChars           int `json:"excerpt_chars,omitempty"`
	Ring3RecentExperiences int `json:"ring3_recent_experiences,omitempty"`

	WorkCardBeliefs int `json:"work_card_beliefs,omitempty"`
}

type ProviderDirectory struct {
	Providers []ProviderInfo
	Broken    []BrokenProviderInfo

	Error                    string
	SkipSignInWithValidToken bool

	Local *LocalModelState

	ProvidersUnchecked bool
}

type BrokenProviderInfo struct {
	Position int    `json:"position"`
	SHA256   string `json:"sha256"`
	Name     string `json:"name,omitempty"`
	Reason   string `json:"reason"`

	Repair string `json:"repair,omitempty"`
}

type ModelCapabilities struct {
	Model string           `json:"model"`
	Takes []CapabilityLine `json:"takes"`
	Gives []CapabilityLine `json:"gives"`
	Tools CapabilityLine   `json:"tools"`

	Window      CapabilityFigure `json:"window"`
	OutputLimit CapabilityFigure `json:"output_limit"`
}

type CapabilityFigure struct {
	Tokens int    `json:"tokens,omitempty"`
	From   string `json:"from"`
}

type CapabilityLine struct {
	Kind    string   `json:"kind"`
	State   string   `json:"state"`
	From    string   `json:"from"`
	Types   []string `json:"types,omitempty"`
	NotSent bool     `json:"not_sent,omitempty"`
}

type ProviderInfo struct {
	Name     string `json:"name"`
	APIType  string `json:"api_type,omitempty"`
	Endpoint string `json:"endpoint"`

	HasKey bool `json:"has_key,omitempty"`

	Chat bool `json:"chat"`

	Local bool `json:"local,omitempty"`

	EmbeddingsModel string `json:"embeddings_model,omitempty"`

	Speech                 *ProviderSpeech `json:"speech,omitempty"`
	Credential             string          `json:"credential,omitempty"`
	DifferingFormatOptions []string        `json:"differing_format_options,omitempty"`
	CredentialInfo         *CredentialInfo `json:"credential_info,omitempty"`
	StatusReason           string          `json:"status_reason,omitempty"`

	StatusUnchanged bool   `json:"status_unchanged,omitempty"`
	Preselect       bool   `json:"preselect,omitempty"`
	PreselectWhy    string `json:"preselect_why,omitempty"`
	PreselectModel  string `json:"preselect_model,omitempty"`
	APIKeyEnv       string `json:"api_key_env,omitempty"`
	DefaultModel    string `json:"default_model,omitempty"`
	ContextLength   int    `json:"context_length,omitempty"`
	MaxOutputTokens int    `json:"max_output_tokens,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`

	EffortLevels []string `json:"effort_levels,omitempty"`

	EffortModel  string `json:"effort_model,omitempty"`
	SummaryField string `json:"summary_field,omitempty"`

	Capabilities *ModelCapabilities `json:"capabilities,omitempty"`

	SummaryLevels   []string `json:"summary_levels,omitempty"`
	ThinkingBudget  int      `json:"thinking_budget,omitempty"`
	ThinkingMode    string   `json:"thinking_mode,omitempty"`
	ThinkingDisplay string   `json:"thinking_display,omitempty"`
	Temperature     *float64 `json:"temperature,omitempty"`
	TopP            *float64 `json:"top_p,omitempty"`

	Extra             map[string]any   `json:"extra,omitempty"`
	Cache             *llm.CachePolicy `json:"cache,omitempty"`
	CacheModes        []string         `json:"cache_modes,omitempty"`
	CacheTTLs         []string         `json:"cache_ttls,omitempty"`
	CacheDiagnostics  bool             `json:"cache_diagnostics,omitempty"`
	CacheKeySupported bool             `json:"cache_key_supported,omitempty"`
	Status            string           `json:"status,omitempty"`
	SubscribeURL      string           `json:"subscribe_url,omitempty"`
	Default           bool             `json:"default,omitempty"`
	Models            []string         `json:"models,omitempty"`
	ConfiguredModels  []string         `json:"configured_models,omitempty"`

	CanSignIn bool `json:"can_sign_in,omitempty"`

	SignInUnmet string      `json:"sign_in_unmet,omitempty"`
	SignIn      *SignInView `json:"signin,omitempty"`
}

type ProviderEdit struct {
	ProviderInfo

	APIKey string `json:"api_key,omitempty"`

	ClearKey bool `json:"clear_key,omitempty"`

	SetEmbeddingsModel bool `json:"-"`

	SetLocal bool `json:"-"`
}

func (e *ProviderEdit) UnmarshalJSON(data []byte) error {
	var wire struct {
		ProviderInfo
		APIKey          string  `json:"api_key"`
		HasKey          *bool   `json:"has_key"`
		EmbeddingsModel *string `json:"embeddings_model"`
		ClearKey        bool    `json:"clear_key"`
		Local           *bool   `json:"local"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*e = ProviderEdit{ProviderInfo: wire.ProviderInfo, APIKey: wire.APIKey,
		ClearKey: wire.ClearKey || (wire.HasKey != nil && !*wire.HasKey)}
	if wire.EmbeddingsModel != nil {
		e.EmbeddingsModel, e.SetEmbeddingsModel = strings.TrimSpace(*wire.EmbeddingsModel), true
	}
	if wire.Local != nil {
		e.Local, e.SetLocal = *wire.Local, true
	}
	return nil
}

type CredentialInfo struct {
	Kind      string `json:"kind"`
	Plan      string `json:"plan,omitempty"`
	Tier      string `json:"tier,omitempty"`
	ExpiresAt string `json:"expires_at,omitempty"`
	Expired   bool   `json:"expired,omitempty"`
	IsAPIKey  bool   `json:"is_api_key,omitempty"`
	Path      string `json:"path,omitempty"`
	Error     string `json:"error,omitempty"`
}

type PluginsState struct {
	Autoload  string              `json:"autoload"`
	Skips     []PluginSkipView    `json:"skips,omitempty"`
	Pending   []PluginPendingView `json:"pending,omitempty"`
	Installed []PluginView        `json:"installed,omitempty"`
	Catalog   []CatalogEntryView  `json:"catalog,omitempty"`

	CatalogURL string `json:"catalog_url"`

	CatalogRefreshMinutes int    `json:"catalog_refresh_minutes,omitempty"`
	CatalogDir            string `json:"catalog_dir,omitempty"`
	CatalogFetchedAt      string `json:"catalog_fetched_at,omitempty"`
	CatalogError          string `json:"catalog_error,omitempty"`
	CatalogUpdates        int    `json:"catalog_updates,omitempty"`

	ContextProviders int `json:"context_providers,omitempty"`
	ContextTimeoutMs int `json:"context_timeout_ms,omitempty"`

	Runtime *RuntimeLimitsView `json:"runtime,omitempty"`

	AuthProfiles   []AuthProfileView `json:"auth_profiles,omitempty"`
	Providers      []ProviderView    `json:"providers,omitempty"`
	ProvidersError string            `json:"providers_error,omitempty"`

	Machine *MachineView `json:"machine,omitempty"`

	Stored                []PluginStoredView `json:"stored,omitempty"`
	StoredError           string             `json:"stored_error,omitempty"`
	StoredRemoved         string             `json:"stored_removed,omitempty"`
	StoredDataSyncPending bool               `json:"stored_data_sync_pending,omitempty"`
	StoredReplacedDays    int                `json:"stored_replaced_days,omitempty"`
}

type PluginStoredView struct {
	ID        string `json:"id"`
	Installed bool   `json:"installed,omitempty"`

	Pending  string `json:"pending,omitempty"`
	Memories int    `json:"memories,omitempty"`
	Replaced int    `json:"replaced,omitempty"`
	Keys     int    `json:"keys,omitempty"`

	DataFiles         int   `json:"data_files,omitempty"`
	DataBytes         int64 `json:"data_bytes,omitempty"`
	DataMarkerPending bool  `json:"data_marker_pending,omitempty"`

	PastedKeys     int      `json:"pasted_keys,omitempty"`
	PastedKeyNames []string `json:"pasted_key_names,omitempty"`

	Receipts int `json:"receipts,omitempty"`

	Files          int    `json:"files,omitempty"`
	Models         int    `json:"models,omitempty"`
	Settings       int    `json:"settings,omitempty"`
	SetAside       bool   `json:"set_aside,omitempty"`
	ForPlugin      string `json:"for_plugin,omitempty"`
	PriorPublisher string `json:"prior_publisher,omitempty"`
	Reason         string `json:"reason,omitempty"`
}

type PluginStoredRequest struct {
	Plugin string `json:"plugin"`
	Kind   string `json:"kind"`
	Before int64  `json:"before,omitempty"`
}

type PluginStoredPage struct {
	Plugin   string               `json:"plugin"`
	Kind     string               `json:"kind"`
	Before   int64                `json:"before,omitempty"`
	Memories []PluginStoredMemory `json:"memories,omitempty"`
	Keys     []PluginStoredKey    `json:"keys,omitempty"`
	Total    int                  `json:"total"`
	Next     int64                `json:"next,omitempty"`
	Error    string               `json:"error,omitempty"`
}

type PluginStoredMemory struct {
	ID         string `json:"id"`
	Text       string `json:"text"`
	StoredAt   string `json:"stored_at"`
	ReplacedBy string `json:"replaced_by,omitempty"`
	ReplacedAt string `json:"replaced_at,omitempty"`
	Temporary  bool   `json:"temporary,omitempty"`
}

type PluginStoredKey struct {
	Key            string `json:"key"`
	Value          string `json:"value"`
	StoredAt       string `json:"stored_at"`
	Temporary      bool   `json:"temporary,omitempty"`
	DeletionMarker bool   `json:"deletion_marker,omitempty"`
}

type MachineView struct {
	State    string   `json:"state"`
	Build    string   `json:"build,omitempty"`
	Linked   int      `json:"linked,omitempty"`
	Update   string   `json:"update,omitempty"`
	CanForce bool     `json:"can_force,omitempty"`
	Reason   string   `json:"reason,omitempty"`
	Remedy   string   `json:"remedy,omitempty"`
	Missing  []string `json:"missing,omitempty"`
	Failing  bool     `json:"failing,omitempty"`

	Warning string `json:"warning,omitempty"`

	Store string `json:"store,omitempty"`

	FloorNotRead bool `json:"floor_not_read,omitempty"`
}

type AuthProfileView struct {
	Name     string `json:"name"`
	Scheme   string `json:"scheme"`
	Provider string `json:"provider,omitempty"`
	ClientID string `json:"client_id,omitempty"`

	HasClientSecret bool     `json:"has_client_secret,omitempty"`
	Scopes          []string `json:"scopes,omitempty"`
	Hosts           []string `json:"hosts,omitempty"`

	Host         string `json:"host,omitempty"`
	Port         int    `json:"port,omitempty"`
	SecretSource string `json:"secret_source,omitempty"`

	State     string   `json:"state"`
	ExpiresAt string   `json:"expires_at,omitempty"`
	Handles   []string `json:"handles,omitempty"`

	CanDevice   bool            `json:"can_device,omitempty"`
	Device      *DeviceCodeView `json:"device,omitempty"`
	Custom      bool            `json:"custom,omitempty"`
	SignIn      *SignInView     `json:"signin,omitempty"`
	RedirectURI string          `json:"redirect_uri,omitempty"`

	Revocation string `json:"revocation,omitempty"`

	Borrowed string `json:"borrowed,omitempty"`

	Error string `json:"error,omitempty"`
}

const (
	SignInPending   = "pending"
	SignInConnected = "connected"
	SignInExpired   = "expired"
	SignInFailed    = "failed"
	SignInCancelled = "cancelled"
)

type SignInView struct {
	Status string          `json:"status"`
	URL    string          `json:"url,omitempty"`
	Device *DeviceCodeView `json:"device,omitempty"`
	Manual bool            `json:"manual,omitempty"`
}

type DeviceCodeView struct {
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete,omitempty"`
	Expires                 string `json:"expires"`
}

type ProviderView struct {
	Name        string        `json:"name"`
	SignIn      string        `json:"sign_in,omitempty"`
	RedirectURI string        `json:"redirect_uri,omitempty"`
	Services    []ServiceView `json:"services"`
	Hosts       []string      `json:"hosts"`
	Device      bool          `json:"device"`

	DeviceExcludes []string `json:"device_excludes,omitempty"`
}

type ServiceView struct {
	Name   string   `json:"name"`
	Read   []string `json:"read"`
	Modify []string `json:"modify"`
}

type AuthProfileEdit struct {
	RedirectURI  string            `json:"redirect_uri,omitempty"`
	Name         string            `json:"name"`
	Provider     string            `json:"provider"`
	ClientID     string            `json:"client_id"`
	ClientSecret string            `json:"client_secret,omitempty"`
	Services     map[string]string `json:"services,omitempty"`
	Scopes       []string          `json:"scopes,omitempty"`
	Hosts        []string          `json:"hosts,omitempty"`
	AuthorizeURL string            `json:"authorize_url,omitempty"`
	TokenURL     string            `json:"token_url,omitempty"`
	DeviceURL    string            `json:"device_url,omitempty"`
	RevokeURL    string            `json:"revoke_url,omitempty"`
}

type RuntimeLimitsView struct {
	MaxInstalledBytes  int64 `json:"max_installed_bytes"`
	MaxFiles           int   `json:"max_files"`
	MaxFileBytes       int64 `json:"max_file_bytes"`
	MaxCompressedBytes int64 `json:"max_compressed_bytes"`
	MaxDepth           int   `json:"max_depth"`
	RootsKept          int   `json:"roots_kept"`
	MaxStartupMS       int64 `json:"max_startup_ms"`

	StopMS           int `json:"stop_ms,omitempty"`
	HandOverMS       int `json:"hand_over_ms,omitempty"`
	SessionControlMS int `json:"session_control_ms,omitempty"`
	RestartAttempts  int `json:"restart_attempts,omitempty"`

	DiskFloorPercent int `json:"disk_floor_percent,omitempty"`
	DiskFloorCapMB   int `json:"disk_floor_cap_mb,omitempty"`
}

type StartupView struct {
	EffectiveMS int64  `json:"effective_ms"`
	RequestedMS int64  `json:"requested_ms"`
	CeilingMS   int64  `json:"ceiling_ms"`
	Source      string `json:"source"`
	Capped      bool   `json:"capped,omitempty"`
}

type PluginLifecycleView struct {
	State       string                 `json:"state"`
	Since       string                 `json:"since,omitempty"`
	Admission   string                 `json:"admission,omitempty"`
	Residue     []string               `json:"residue,omitempty"`
	RetryAt     string                 `json:"retry_at,omitempty"`
	Activations []PluginActivationView `json:"activations,omitempty"`
	Refusal     *PluginRefusalView     `json:"refusal,omitempty"`

	Held string `json:"held,omitempty"`
}

type PluginActivationView struct {
	Gen     uint64           `json:"gen"`
	Role    string           `json:"role"`
	Version string           `json:"version,omitempty"`
	Since   string           `json:"since,omitempty"`
	Timings map[string]int64 `json:"timings_ms,omitempty"`

	Selection *PluginSelectionView `json:"selection,omitempty"`

	Checks *PluginChecksView `json:"checks,omitempty"`
}

type PluginChecksView struct {
	State    string `json:"state"`
	Variant  string `json:"variant,omitempty"`
	At       string `json:"at,omitempty"`
	Check    string `json:"check,omitempty"`
	Outcome  string `json:"outcome,omitempty"`
	Words    string `json:"words,omitempty"`
	Timeouts int    `json:"timeouts,omitempty"`
}

type PluginSelectionView struct {
	Variant  string                `json:"variant"`
	Kept     bool                  `json:"kept,omitempty"`
	Excluded []PluginExclusionView `json:"excluded,omitempty"`

	Better string `json:"better,omitempty"`

	Sets []PluginSetView `json:"sets,omitempty"`

	Needs string `json:"needs,omitempty"`
}

type PluginSetView struct {
	Variant   string             `json:"variant"`
	Chosen    bool               `json:"chosen,omitempty"`
	Why       string             `json:"why,omitempty"`
	Storage   string             `json:"storage,omitempty"`
	Bandwidth string             `json:"bandwidth,omitempty"`
	Resources string             `json:"resources,omitempty"`
	Reasons   []PluginReasonView `json:"reasons,omitempty"`

	Arriving bool `json:"arriving,omitempty"`
}

type PluginReasonView struct {
	Words  string `json:"words"`
	Remedy string `json:"remedy,omitempty"`
}

type PluginExclusionView struct {
	Variant string   `json:"variant"`
	Reasons []string `json:"reasons"`
}

type PluginRefusalView struct {
	Stage    string `json:"stage"`
	Class    string `json:"class"`
	Cause    string `json:"cause"`
	Remedy   string `json:"remedy,omitempty"`
	Evidence string `json:"evidence,omitempty"`
	Cleanup  string `json:"cleanup,omitempty"`

	WakesOn []string `json:"wakes_on,omitempty"`

	HostLimit bool `json:"host_limit,omitempty"`

	PackageFault bool `json:"package_fault,omitempty"`
}

type PluginView struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Tier    string `json:"tier"`

	Kind    string `json:"kind"`
	Mode    string `json:"mode"`
	Variant string `json:"variant"`

	Publisher   string `json:"publisher,omitempty"`
	PublisherID string `json:"publisher_id,omitempty"`

	Title        string              `json:"title,omitempty"`
	Description  string              `json:"description,omitempty"`
	Family       string              `json:"family,omitempty"`
	Interfaces   []string            `json:"interfaces,omitempty"`
	Capabilities []string            `json:"capabilities,omitempty"`
	Runtime      string              `json:"runtime,omitempty"`
	PackageHash  string              `json:"package_hash,omitempty"`
	Tools        []string            `json:"tools,omitempty"`
	PrimaryTools []string            `json:"primary_tools,omitempty"`
	Settings     []PluginSettingView `json:"settings,omitempty"`

	Applies string `json:"applies,omitempty"`

	SessionSettings map[string]map[string]any `json:"session_settings,omitempty"`

	Acts []PluginActView `json:"acts,omitempty"`

	Grants PluginGrantsView `json:"grants"`

	Accelerator *AcceleratorView `json:"accelerator,omitempty"`
	Readiness   *ReadinessView   `json:"readiness,omitempty"`

	Startup *StartupView `json:"startup,omitempty"`

	Lifecycle *PluginLifecycleView `json:"lifecycle,omitempty"`

	Models []ModelView `json:"models,omitempty"`

	Probes *PluginProbesView `json:"probes,omitempty"`

	Operations []PluginOperationView `json:"operations,omitempty"`
}

type PluginOperationView struct {
	Tool                string `json:"tool"`
	Operation           string `json:"operation,omitempty"`
	Summary             string `json:"summary,omitempty"`
	Confirms            bool   `json:"confirms,omitempty"`
	Published           bool   `json:"published,omitempty"`
	UnconfirmedByDesign string `json:"unconfirmed_by_design,omitempty"`
}

type PluginProbesView struct {
	State string `json:"state"`
	At    string `json:"at,omitempty"`
	Words string `json:"words,omitempty"`
}

type PluginGrantsView struct {
	Interactions bool     `json:"interactions"`
	Listed       bool     `json:"listed"`
	KV           bool     `json:"kv"`
	Memory       bool     `json:"memory"`
	Voice        bool     `json:"voice"`
	Embeddings   bool     `json:"embeddings"`
	Tools        bool     `json:"tools"`
	Files        bool     `json:"files"`
	Hosts        []string `json:"hosts,omitempty"`
	Handles      []string `json:"handles,omitempty"`

	Local                []string `json:"local,omitempty"`
	PlaintextCredentials bool     `json:"plaintext_credentials,omitempty"`

	AutoConfirm []string `json:"auto_confirm,omitempty"`
	ReadOnly    bool     `json:"read_only"`

	WithheldReason string `json:"withheld_reason,omitempty"`
}

type ModelView struct {
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	Present bool   `json:"present"`
	Partial int64  `json:"partial,omitempty"`
}

type AcceleratorView struct {
	OS               string   `json:"os"`
	Arch             string   `json:"arch"`
	Backend          string   `json:"backend"`
	Operators        []string `json:"operators,omitempty"`
	RuntimeLibraries []string `json:"runtime_libraries,omitempty"`
	Precision        string   `json:"precision"`
	Models           []string `json:"models"`
	MemoryBytes      int64    `json:"memory_bytes"`
	SessionLimit     int      `json:"session_limit"`
	Fallback         string   `json:"fallback"`
}

type ReadinessView struct {
	ModelsLoaded int    `json:"models_loaded"`
	Accelerator  string `json:"accelerator"`
	ProbeMS      int    `json:"probe_ms"`

	Differs string `json:"differs,omitempty"`
}

type CatalogEntryView struct {
	ID          string `json:"id"`
	Version     string `json:"version"`
	Tier        string `json:"tier"`
	Summary     string `json:"summary,omitempty"`
	Description string `json:"description,omitempty"`
	Publisher   string `json:"publisher,omitempty"`
	Homepage    string `json:"homepage,omitempty"`
	License     string `json:"license,omitempty"`

	Title            string   `json:"title,omitempty"`
	Category         string   `json:"category,omitempty"`
	Keywords         []string `json:"keywords,omitempty"`
	Updated          string   `json:"updated,omitempty"`
	Size             int64    `json:"size,omitempty"`
	Available        bool     `json:"available"`
	Installed        bool     `json:"installed"`
	InstalledVersion string   `json:"installed_version,omitempty"`
	InstalledTier    string   `json:"installed_tier,omitempty"`
	UpdateAvailable  bool     `json:"update_available,omitempty"`

	Pending     string `json:"pending,omitempty"`
	PendingText string `json:"pending_text,omitempty"`

	Needs string `json:"needs,omitempty"`

	Remakes       int64 `json:"remakes,omitempty"`
	RemakeSeconds int64 `json:"remake_seconds,omitempty"`

	Requires string `json:"requires,omitempty"`

	Build string `json:"build,omitempty"`

	TargetSHA256 string `json:"target_sha256,omitempty"`
	FromSHA256   string `json:"from_sha256,omitempty"`

	StartVersion string `json:"start_version,omitempty"`
	StartSHA256  string `json:"start_sha256,omitempty"`

	PackageDir     string `json:"package_dir,omitempty"`
	ManualRecovery bool   `json:"manual_recovery,omitempty"`
}

const (
	SettingModelsReady    = "ready"
	SettingModelsFetching = "fetching"
	SettingModelsWaiting  = "waiting"
	SettingModelsStopped  = "stopped"
	SettingModelsAbsent   = "absent"
)

type SettingModelsView struct {
	State        string `json:"state"`
	FilesPresent int    `json:"files_present"`
	FilesTotal   int    `json:"files_total"`
	BytesPresent int64  `json:"bytes_present"`
	BytesTotal   int64  `json:"bytes_total"`
	LastError    string `json:"last_error,omitempty"`
	RetryAt      string `json:"retry_at,omitempty"`
	Remedy       string `json:"remedy,omitempty"`
}

type PluginSettingView struct {
	Key         string `json:"key"`
	Type        string `json:"type"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Default     any    `json:"default,omitempty"`
	Value       any    `json:"value,omitempty"`
	Effective   any    `json:"effective,omitempty"`
	Invalid     string `json:"invalid,omitempty"`

	Models *SettingModelsView `json:"models,omitempty"`

	Undeclared bool              `json:"undeclared,omitempty"`
	Values     []string          `json:"values,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
	Required   bool              `json:"required,omitempty"`
	Minimum    *float64          `json:"minimum,omitempty"`
	Maximum    *float64          `json:"maximum,omitempty"`
	Handles    []string          `json:"handles,omitempty"`

	Scope string `json:"scope,omitempty"`

	OAuth *SettingOAuthHintView `json:"oauth,omitempty"`

	KeyKept bool   `json:"key_kept,omitempty"`
	KeyHost string `json:"key_host,omitempty"`
	KeyNot  string `json:"key_not,omitempty"`

	ChoicesFrom bool `json:"choices_from,omitempty"`

	Account *SettingAccountView `json:"account,omitempty"`
}

type SettingAccountView struct {
	Hosts   []string       `json:"hosts,omitempty"`
	Not     string         `json:"not,omitempty"`
	Granted bool           `json:"granted,omitempty"`
	Offers  []AccountOffer `json:"offers,omitempty"`
}

type AccountOffer struct {
	Name  string `json:"name"`
	State string `json:"state"`
	Not   string `json:"not,omitempty"`
}

type SettingChoice struct {
	Value string `json:"value"`
	Label string `json:"label,omitempty"`
}

type SettingChoicesReply struct {
	Plugin  string          `json:"plugin"`
	Key     string          `json:"key"`
	Choices []SettingChoice `json:"choices,omitempty"`
	Error   string          `json:"error,omitempty"`
}

type SettingOAuthHintView struct {
	Provider string   `json:"provider"`
	Services []string `json:"services,omitempty"`
}

type PluginActView struct {
	ID        string           `json:"id"`
	Operation string           `json:"operation"`
	Summary   string           `json:"summary,omitempty"`
	Effects   string           `json:"effects,omitempty"`
	Args      map[string]any   `json:"args"`
	Finals    []PluginActFinal `json:"finals,omitempty"`
	Session   string           `json:"session,omitempty"`
	Proposed  string           `json:"proposed"`
	Expires   string           `json:"expires"`
}

type PluginActFinal struct {
	Sequence int64  `json:"sequence"`
	Text     string `json:"text"`
	Heard    bool   `json:"heard"`
}

type PluginSkipView struct {
	Kind    string `json:"kind,omitempty"`
	Dir     string `json:"dir"`
	Package string `json:"package,omitempty"`
	ID      string `json:"id"`
	Tier    string `json:"tier"`
	Reason  string `json:"reason"`
}

type PluginPendingView struct {
	ID        string `json:"id"`
	Version   string `json:"version"`
	Phase     string `json:"phase"`
	Since     string `json:"since,omitempty"`
	Summary   string `json:"summary"`
	Attempt   int    `json:"attempt,omitempty"`
	LastError string `json:"last_error,omitempty"`

	Remedy          string      `json:"remedy,omitempty"`
	Resumes         bool        `json:"resumes,omitempty"`
	RetryAt         string      `json:"retry_at,omitempty"`
	BytesPresent    int64       `json:"bytes_present"`
	BytesTotal      int64       `json:"bytes_total"`
	FilesPresent    int         `json:"files_present"`
	FilesTotal      int         `json:"files_total"`
	RuntimeDeclared bool        `json:"runtime_declared,omitempty"`
	RuntimePresent  bool        `json:"runtime_present,omitempty"`
	RuntimeBytes    int64       `json:"runtime_bytes,omitempty"`
	Models          []ModelView `json:"models,omitempty"`

	Refusal *PluginRefusalView `json:"refusal,omitempty"`
	Residue []string           `json:"residue,omitempty"`

	Lifecycle *PluginLifecycleView `json:"lifecycle,omitempty"`
	CleanupAt string               `json:"cleanup_at,omitempty"`

	Selection *PluginSelectionView `json:"selection,omitempty"`

	SafeStop string `json:"safe_stop,omitempty"`

	UpdateVersion string `json:"update_version,omitempty"`
	UpdateBuild   string `json:"update_build,omitempty"`
	TargetSHA256  string `json:"target_sha256,omitempty"`
	FromSHA256    string `json:"from_sha256,omitempty"`

	StartSHA256 string `json:"start_sha256,omitempty"`

	PackageDir     string `json:"package_dir,omitempty"`
	ManualRecovery bool   `json:"manual_recovery,omitempty"`
}

type DashboardState struct {
	Host         string `json:"host"`
	Port         int    `json:"port"`
	TLS          bool   `json:"tls"`
	Origin       string `json:"origin,omitempty"`
	RequireToken bool   `json:"require_token"`

	TokenShort bool `json:"token_short,omitempty"`

	AccessCodeSeconds int `json:"access_code_seconds"`

	PendingAddr  string `json:"pending_addr,omitempty"`
	PendingError string `json:"pending_error,omitempty"`

	Settings []SettingRead `json:"settings,omitempty"`
}

type PublicNameState struct {
	Status    string  `json:"status"`
	Name      string  `json:"name,omitempty"`
	Origin    string  `json:"origin,omitempty"`
	NotAfter  string  `json:"not_after,omitempty"`
	RenewAt   string  `json:"renew_at,omitempty"`
	DaysLeft  float64 `json:"days_left,omitempty"`
	LastError string  `json:"last_error,omitempty"`
	TLS       bool    `json:"tls"`
	CanClaim  bool    `json:"can_claim"`

	ServiceDeclined bool `json:"service_declined,omitempty"`

	Address      string `json:"address,omitempty"`
	RouteError   string `json:"route_error,omitempty"`
	ResolvesTo   string `json:"resolves_to,omitempty"`
	ResolveError string `json:"resolve_error,omitempty"`

	Zone        string `json:"zone,omitempty"`
	ServiceZone string `json:"service_zone,omitempty"`
	CanMove     bool   `json:"can_move"`

	Relay          string `json:"relay,omitempty"`
	RelayConnected bool   `json:"relay_connected,omitempty"`
	RelayError     string `json:"relay_error,omitempty"`

	RouteMode     string         `json:"route_mode,omitempty"`
	RelayEndpoint string         `json:"relay_endpoint,omitempty"`
	Relays        *[]RelayChoice `json:"relays,omitempty"`

	DirectOrigin string   `json:"direct_origin,omitempty"`
	MovesWith    []string `json:"moves_with,omitempty"`

	DirectAddresses  *[]string `json:"direct_addresses,omitempty"`
	MachineAddresses []string  `json:"machine_addresses,omitempty"`

	HeldFamilies []HeldFamily `json:"held_families,omitempty"`
}

type HeldFamily struct {
	Family    string   `json:"family"`
	Addresses []string `json:"addresses"`
}

type RelayChoice struct {
	Name      string `json:"name"`
	Port      int    `json:"port"`
	Origin    string `json:"origin,omitempty"`
	Suggested bool   `json:"suggested,omitempty"`
}

type UpdatesConfigState struct {
	Automatic bool `json:"automatic"`

	CheckIntervalMinutes int `json:"check_interval_minutes,omitempty"`
}

type AgencyConfigState struct {
	PreferLocalForRoles bool `json:"prefer_local_for_roles"`

	RhythmSeconds int `json:"rhythm_seconds,omitempty"`
	OutcomeWindow int `json:"outcome_window,omitempty"`

	ToolOutcomeMin    int            `json:"tool_outcome_min,omitempty"`
	ToolOutcomeWindow int            `json:"tool_outcome_window,omitempty"`
	TurnTokenBudget   limits.Ceiling `json:"turn_token_budget,omitzero"`

	TurnSecondsLocal int `json:"turn_seconds_local,omitempty"`

	ToolSchemaRefusals int `json:"tool_schema_refusals,omitempty"`

	TurnCheckpointCalls       limits.Ceiling `json:"turn_checkpoint_calls,omitzero"`
	TurnCheckpointGraceRounds int            `json:"turn_checkpoint_grace_rounds,omitempty"`
	MaxTurnContinuations      limits.Ceiling `json:"max_turn_continuations,omitzero"`

	TurnCheckpointSlack int `json:"turn_checkpoint_slack,omitempty"`

	ContinuationWallSeconds int `json:"continuation_wall_seconds,omitempty"`
	AlarmWallSeconds        int `json:"alarm_wall_seconds,omitempty"`
	HarvestWallSeconds      int `json:"harvest_wall_seconds,omitempty"`

	WorkLineMaxChars int `json:"work_line_max_chars,omitempty"`

	Roles []RoleState `json:"roles,omitempty"`
}

type RoleState struct {
	Name        string `json:"name"`
	Provider    string `json:"provider"`
	Model       string `json:"model"`
	Description string `json:"description,omitempty"`
}

type CognitionConfigState struct {
	ConsolidateBatch           int    `json:"consolidate_batch,omitempty"`
	ConsolidateMaxOps          int    `json:"consolidate_max_ops,omitempty"`
	FacilityMaxOutputTokens    int    `json:"facility_max_output_tokens,omitempty"`
	ConsolidateSpacingSeconds  int    `json:"consolidate_spacing_seconds,omitempty"`
	MorningBriefAt             string `json:"morning_brief_at,omitempty"`
	SelfModelEveryMinutes      int    `json:"self_model_every_minutes,omitempty"`
	IdentityReviewEveryMinutes int    `json:"identity_review_every_minutes,omitempty"`
	SelfModelEvidenceRows      int    `json:"self_model_evidence_rows,omitempty"`
	SelfModelSpokenRows        int    `json:"self_model_spoken_rows,omitempty"`

	MorningBriefDefault string `json:"morning_brief_default"`

	PulseSeconds int                     `json:"pulse_seconds"`
	Settings     []CognitionSettingState `json:"settings"`

	InputBudget       int                       `json:"input_budget,omitempty"`
	InputBudgetSource string                    `json:"input_budget_source,omitempty"`
	Conditions        []CognitionConditionState `json:"conditions"`

	OverridesDigest string `json:"overrides_digest"`

	OverridesBlock json.RawMessage `json:"overrides_block,omitempty"`

	OverridesUnused []string `json:"overrides_unused,omitempty"`
}

type CognitionSettingState struct {
	Key           string `json:"key"`
	Min           int    `json:"min"`
	Max           int    `json:"max"`
	Default       int    `json:"default"`
	Unit          string `json:"unit"`
	ZeroIsDefault bool   `json:"zero_is_default"`
	Held          string `json:"held,omitempty"`

	Card             string `json:"card,omitempty"`
	PerModel         string `json:"per_model,omitempty"`
	Unlimited        bool   `json:"unlimited,omitempty"`
	DefaultUnlimited bool   `json:"default_unlimited,omitempty"`

	Value limits.Ceiling `json:"value,omitzero"`

	Effective LimitEffective `json:"effective"`

	Overrides []LimitOverride `json:"overrides,omitempty"`
}

type LimitEffective struct {
	Value    limits.Ceiling `json:"value"`
	Level    string         `json:"level"`
	Provider string         `json:"provider,omitempty"`
	Model    string         `json:"model,omitempty"`
}

type LimitOverride struct {
	Provider string         `json:"provider"`
	Model    string         `json:"model,omitempty"`
	Value    limits.Ceiling `json:"value"`
	Held     string         `json:"held,omitempty"`
}

type CognitionConditionState struct {
	Facility string `json:"facility"`
	Kind     string `json:"kind"`
	Said     string `json:"said"`
	At       string `json:"at"`
}

type LogsConfigState struct {
	Dir          string `json:"dir"`
	MaxBackups   int    `json:"max_backups"`
	CompressDays int    `json:"compress_days"`

	MaxBytes        int64 `json:"max_bytes"`
	MaxBytesDefault int64 `json:"max_bytes_default"`

	MaxTotalBytes        int64 `json:"max_total_bytes"`
	MaxTotalBytesDefault int64 `json:"max_total_bytes_default"`
}

type UpdateState struct {
	CurrentVersion   string `json:"current_version"`
	AvailableVersion string `json:"available_version,omitempty"`
	InstalledVersion string `json:"installed_version,omitempty"`
	NeedsRestart     bool   `json:"needs_restart,omitempty"`
	Error            string `json:"error,omitempty"`
	CheckedAt        string `json:"checked_at,omitempty"`
	Checking         bool   `json:"checking,omitempty"`
	Enabled          bool   `json:"enabled"`
	Automatic        bool   `json:"automatic"`
	StageRefusal     string `json:"stage_refusal,omitempty"`
	ReleaseURL       string `json:"release_url,omitempty"`

	CheckIntervalMinutes int `json:"check_interval_minutes,omitempty"`

	Package *UpdatePackage `json:"package,omitempty"`

	AnnouncedVersion string `json:"announced_version,omitempty"`
	AnnouncedOn      string `json:"announced_on,omitempty"`
	AnnouncedFrom    string `json:"announced_from,omitempty"`

	AnnouncedNotOffered bool `json:"announced_not_offered,omitempty"`
	AnnouncedBehind     bool `json:"announced_behind,omitempty"`

	HighestVersion   string `json:"highest_version,omitempty"`
	HighestPublished string `json:"highest_published,omitempty"`
	HighestVerified  string `json:"highest_verified,omitempty"`

	Lists string `json:"lists,omitempty"`

	ListsNote string `json:"lists_note,omitempty"`

	RunningWithdrawn bool   `json:"running_withdrawn,omitempty"`
	RunningUnknown   string `json:"running_unknown,omitempty"`

	PreviousKept string `json:"previous_kept,omitempty"`

	Stranded     []UpdateStranded `json:"stranded,omitempty"`
	StrandedNote string           `json:"stranded_note,omitempty"`
}

type UpdateStranded struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Reason  string `json:"reason"`
}

type UpdatePackage struct {
	Version string `json:"version"`
	Path    string `json:"path,omitempty"`
	Refusal string `json:"refusal,omitempty"`
}

type MaintenanceConfigState struct {
	Enabled    bool `json:"enabled"`
	BackupKeep int  `json:"backup_keep"`
}

type ConfigState struct {
	Maintenance MaintenanceConfigState `json:"maintenance"`

	SecretsOK bool           `json:"secrets_ok"`
	Database  DatabaseState  `json:"database"`
	LLM       LLMConfigState `json:"llm"`

	Speech    SpeechConfigState `json:"speech"`
	Dashboard DashboardState    `json:"dashboard"`
	Plugins   PluginsState      `json:"plugins"`

	CredentialKinds []string           `json:"credential_kinds,omitempty"`
	Witness         WitnessConfigState `json:"witness"`
	Genesis         GenesisConfigState `json:"genesis"`
	Prompt          PromptConfigState  `json:"prompt"`
	Agency          AgencyConfigState  `json:"agency"`

	Tools ToolsConfigState `json:"tools"`

	Record RecordConfigState `json:"record"`

	Cognition       CognitionConfigState `json:"cognition"`
	Updates         UpdatesConfigState   `json:"updates"`
	Logs            LogsConfigState      `json:"logs"`
	Timezone        string               `json:"timezone"`
	RestartRequired []string             `json:"restart_required"`
	PublicName      PublicNameState      `json:"public_name"`

	Contacts []ContactState `json:"contacts"`
}

type ToolsConfigState struct {
	WebFetchMaxBytes int `json:"webfetch_max_bytes"`
}

type RecordConfigState struct {
	ToolResultRunes int `json:"tool_result_runes"`
}

type ContactState struct {
	Name     string `json:"name"`
	Channel  string `json:"channel"`
	Address  string `json:"address"`
	Wake     bool   `json:"wake"`
	Operator bool   `json:"operator"`
}

type ContinuityState struct {
	LedgerSeq   uint64 `json:"ledger_seq"`
	AnchoredSeq int64  `json:"anchored_seq"`
	WitnessedAt string `json:"witnessed_at"`
	Unanchored  int64  `json:"unanchored"`
	WitnessURL  string `json:"witness_url"`
	LifeTicks   int64  `json:"lifetime_ticks"`

	Mode          string `json:"mode"`
	SafeReason    string `json:"safe_reason"`
	DegradedSince string `json:"degraded_since"`

	DegradedWhy string `json:"degraded_why,omitempty"`

	SafeCleared string `json:"safe_cleared,omitempty"`

	WitnessForm string `json:"witness_form,omitempty"`

	ServingUnkept string `json:"serving_unkept,omitempty"`

	ReviewAt     string `json:"review_at,omitempty"`
	ReviewStatus string `json:"review_status,omitempty"`
	ReviewIssues int    `json:"review_issues,omitempty"`

	ReviewLines []string `json:"review_lines,omitempty"`
}

type StatsResponse struct {
	Born bool   `json:"born"`
	Name string `json:"name"`

	NameUnread      bool   `json:"name_unread"`
	BeliefCount     int    `json:"belief_count"`
	ReflectionCount int    `json:"reflection_count"`
	ExperienceCount int    `json:"experience_count"`
	IntentionCount  int    `json:"intention_count"`
	LedgerSeq       uint64 `json:"ledger_seq"`
	LifetimeTicks   int64  `json:"lifetime_ticks"`
	Uptime          string `json:"uptime"`

	ForegroundHolds []string `json:"foreground_holds,omitempty"`

	ForegroundOS string `json:"foreground_os,omitempty"`

	MalformedCalls  uint64 `json:"malformed_calls"`
	SuspiciousPaths uint64 `json:"suspicious_paths"`

	DuplicateArgKeys uint64 `json:"duplicate_arg_keys"`

	Version string `json:"version,omitempty"`
	Build   string `json:"build,omitempty"`

	VoiceMaxFrameBytes int          `json:"voice_max_frame_bytes,omitempty"`
	Update             *UpdateState `json:"update,omitempty"`
	PluginUpdates      int          `json:"plugin_updates,omitempty"`

	UninstallOffered bool `json:"uninstall_offered,omitempty"`

	CredentialWarning string `json:"credential_warning,omitempty"`

	RollbackRemoved string `json:"rollback_removed,omitempty"`

	LastTurn string `json:"last_turn,omitempty"`

	Accounted uint64 `json:"accounted,omitempty"`

	Voice bool `json:"voice"`

	VoiceEngine bool `json:"voice_engine"`

	VoiceState  string `json:"voice_state"`
	VoiceReason string `json:"voice_reason,omitempty"`

	VoiceSource string `json:"voice_source,omitempty"`

	VoiceListen       string `json:"voice_listen,omitempty"`
	VoiceSpeak        string `json:"voice_speak,omitempty"`
	VoiceModeRevision uint64 `json:"voice_mode_revision,omitempty"`

	ReplyVoice string `json:"reply_voice,omitempty"`

	VoiceSpeaker string `json:"voice_speaker,omitempty"`

	Speakers *SpeakerPolicyState `json:"speakers,omitempty"`

	Expert bool `json:"expert"`

	HostedOnPhone bool `json:"hosted_on_phone,omitempty"`

	Notices *NoticeRoute `json:"notices,omitempty"`
}

type OutboxItem struct {
	ID      string `json:"id"`
	To      string `json:"to"`
	Content string `json:"content"`
}

type WorkSessionItem struct {
	ID          string `json:"id"`
	Description string `json:"description"`
	Status      string `json:"status"`
	Result      string `json:"result,omitempty"`
	Project     string `json:"project,omitempty"`

	Grade *GradeView `json:"grade,omitempty"`

	NextMove         string `json:"next_move,omitempty"`
	ExpectedEvidence string `json:"expected_evidence,omitempty"`
	Falsifier        string `json:"falsifier,omitempty"`
	EvidenceClass    string `json:"evidence_class,omitempty"`
	EvidenceReadback string `json:"evidence_readback,omitempty"`

	Check    string `json:"check,omitempty"`
	CheckRun string `json:"check_run,omitempty"`
}

type GradeView struct {
	Grade   string `json:"grade"`
	Comment string `json:"comment,omitempty"`
	Turn    uint64 `json:"turn"`
}

type GradeRequest struct {
	Session string `json:"session"`
	Grade   string `json:"grade"`
	Comment string `json:"comment,omitempty"`
	Item    string `json:"item,omitempty"`
}

type ResumeView struct {
	Session     string `json:"session"`
	Description string `json:"description"`
	Promise     string `json:"promise,omitempty"`
	Kind        string `json:"kind,omitempty"`
	Counterpart string `json:"counterpart,omitempty"`
	On          string `json:"on"`
}

type WideningOffer struct {
	Counterpart string                   `json:"counterpart"`
	Name        string                   `json:"name"`
	From        string                   `json:"from"`
	To          string                   `json:"to"`
	Digest      string                   `json:"digest"`
	Press       string                   `json:"press"`
	Completions []WideningCompletionView `json:"completions"`
}

type WideningCompletionView struct {
	ID          string `json:"id"`
	Description string `json:"description"`
	Result      string `json:"result,omitempty"`
	At          string `json:"at"`
	Audited     bool   `json:"audited"`
}

type WorkState struct {
	Live   []WorkSessionItem `json:"live"`
	Queued int               `json:"queued"`

	NothingScheduled bool              `json:"nothing_scheduled"`
	Delivered        []WorkSessionItem `json:"delivered"`

	Stage    string         `json:"stage"`
	Resumes  *ResumeView    `json:"resumes,omitempty"`
	Widening *WideningOffer `json:"widening,omitempty"`

	Alarms []AlarmView `json:"alarms"`

	NextPassAt *int64 `json:"next_pass_at,omitempty"`
}

type AlarmView struct {
	ID      string `json:"id"`
	Tag     string `json:"tag,omitempty"`
	Message string `json:"message"`
	DueAt   int64  `json:"due_at"`
	Every   *int64 `json:"every,omitempty"`
	FiredAt *int64 `json:"fired_at,omitempty"`
}

type WorkspaceState struct {
	Project ProjectState      `json:"project"`
	Files   []WorkspaceFile   `json:"files,omitempty"`
	Work    []WorkSessionItem `json:"work,omitempty"`

	FilesTotal  int  `json:"files_total,omitempty"`
	FilesCapped bool `json:"files_capped,omitempty"`

	WorkCapped bool `json:"work_capped,omitempty"`
}

type WorkspaceFile struct {
	Name string `json:"name"`
	Dir  bool   `json:"dir"`
	Size int64  `json:"size"`
}

type SandboxState struct {
	Root       string   `json:"root"`
	ExtraRoots []string `json:"extra_roots"`
	Off        bool     `json:"off"`

	HeldWhy string `json:"held_why,omitempty"`
	Held    string `json:"held,omitempty"`

	Labelled string `json:"labelled,omitempty"`

	HeldRoots map[string]string `json:"held_roots,omitempty"`

	LoginPromise string `json:"login_promise,omitempty"`

	AccountHomeReach string `json:"account_home_reach,omitempty"`

	AccountHomeScope string `json:"account_home_scope,omitempty"`

	AgentNotes *AgentNotesState `json:"agent_notes,omitempty"`
}

type AgentNotesState struct {
	Copied bool   `json:"copied"`
	Folder string `json:"folder,omitempty"`
}

const (
	AgentNotesSafe   = "SAFE"
	AgentNotesOff    = "OFF"
	AgentNotesExists = "EXISTS"
	AgentNotesFailed = "FAILED"
)

type AgentNotesRefusal struct {
	Code   string
	Reason string
}

func (e *AgentNotesRefusal) Error() string { return e.Reason }

type ProjectState struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	State       string `json:"state"`
	Focus       string `json:"focus,omitempty"`
	Dir         string `json:"dir"`
	Active      bool   `json:"active"`

	Created string `json:"created,omitempty"`

	Attributes map[string]any `json:"attributes,omitempty"`

	Contract *ProjectContract `json:"contract,omitempty"`
	Parent   string           `json:"parent,omitempty"`

	Progress *ContractProgress `json:"progress,omitempty"`
}

type ProjectContract struct {
	Outcome     string   `json:"outcome,omitempty"`
	Acceptance  []string `json:"acceptance,omitempty"`
	Constraints []string `json:"constraints,omitempty"`

	AgreedBy string `json:"agreed_by,omitempty"`
	AgreedAt string `json:"agreed_at,omitempty"`
}

type ProjectRequest struct {
	Action      string          `json:"action"`
	ID          string          `json:"id,omitempty"`
	Name        string          `json:"name,omitempty"`
	Description *string         `json:"description,omitempty"`
	Focus       *string         `json:"focus,omitempty"`
	Attributes  *map[string]any `json:"attributes,omitempty"`

	Parent   *string          `json:"parent,omitempty"`
	Contract *ProjectContract `json:"contract,omitempty"`
}

type AskView struct {
	ID        string         `json:"id"`
	Kind      string         `json:"kind"`
	From      string         `json:"from"`
	Text      string         `json:"text"`
	Heard     string         `json:"heard,omitempty"`
	Choices   []string       `json:"choices,omitempty"`
	Connector string         `json:"connector,omitempty"`
	Session   string         `json:"session,omitempty"`
	Plugin    string         `json:"plugin,omitempty"`
	Operation string         `json:"operation,omitempty"`
	Effects   string         `json:"effects,omitempty"`
	Args      map[string]any `json:"args,omitempty"`
	Proposed  string         `json:"proposed"`
	Expires   string         `json:"expires,omitempty"`
}

type AskAnswer struct {
	ID     string `json:"id"`
	Answer string `json:"answer"`
	Choice string `json:"choice,omitempty"`
	Text   string `json:"text,omitempty"`
	Scope  string `json:"scope,omitempty"`
}

type PluginAction struct {
	Action string `json:"action"`
	ID     string `json:"id"`

	Act string `json:"act,omitempty"`

	TargetVersion string `json:"target_version,omitempty"`
	TargetSHA256  string `json:"target_sha256,omitempty"`
	FromSHA256    string `json:"from_sha256,omitempty"`

	LegacyVersion string `json:"version,omitempty"`
	LegacySHA256  string `json:"sha256,omitempty"`
}

type PluginKeyRequest struct {
	Plugin        string `json:"plugin"`
	Key           string `json:"key"`
	Secret        string `json:"secret,omitempty"`
	ExpectSubject string `json:"expect_subject,omitempty"`
}

type ClientMessage struct {
	RequestOptions    *conversation.RequestOptions `json:"request_options,omitempty"`
	InteractionWindow *interaction.WindowQuery     `json:"interaction_window,omitempty"`

	AccessCode string `json:"access_code,omitempty"`

	AccessCodeLocal bool `json:"access_code_local,omitempty"`

	InteractionQuery *interaction.Query `json:"interaction_query,omitempty"`
	MailRepair       *MailRepairRequest `json:"mail_repair,omitempty"`
	Messages         *MessagesRequest   `json:"messages,omitempty"`
	RequestID        string             `json:"request_id,omitempty"`
	Type             string             `json:"type"`
	Message          string             `json:"message"`
	Attachments      []string           `json:"attachments,omitempty"`
	Query            string             `json:"query"`

	BeliefID    string             `json:"belief_id,omitempty"`
	Genesis     *GenesisRequest    `json:"genesis"`
	Tool        string             `json:"tool"`
	Config      map[string]any     `json:"config"`
	Tokens      map[string]string  `json:"tokens,omitempty"`
	Enabled     bool               `json:"enabled"`
	Project     *ProjectRequest    `json:"project,omitempty"`
	Plugin      *PluginAction      `json:"plugin,omitempty"`
	Ask         *AskAnswer         `json:"ask,omitempty"`
	Profile     string             `json:"profile,omitempty"`
	PluginKey   *PluginKeyRequest  `json:"plugin_key,omitempty"`
	ProfileEdit *AuthProfileEdit   `json:"profile_edit,omitempty"`
	Grade       *GradeRequest      `json:"grade,omitempty"`
	Root        string             `json:"root,omitempty"`
	SandboxOff  *bool              `json:"sandbox_off,omitempty"`
	Provider    string             `json:"provider,omitempty"`
	APIKey      string             `json:"api_key,omitempty"`
	BaseURL     string             `json:"base_url,omitempty"`
	Direction   string             `json:"direction,omitempty"`
	Search      string             `json:"search,omitempty"`
	Language    string             `json:"language,omitempty"`
	Name        string             `json:"name,omitempty"`
	Q           string             `json:"q,omitempty"`
	Days        int                `json:"days,omitempty"`
	Entry       *ProviderEdit      `json:"entry,omitempty"`
	Position    *int               `json:"position,omitempty"`
	EntrySHA256 string             `json:"entry_sha256,omitempty"`
	Input       string             `json:"input,omitempty"`
	Effort      string             `json:"effort,omitempty"`
	Voice       *VoiceRequest      `json:"voice,omitempty"`
	Backups     *ContinuityRequest `json:"backups,omitempty"`
	RestoreNew  *RestoreNewRequest `json:"restore_new,omitempty"`

	Stored *PluginStoredRequest `json:"stored,omitempty"`

	LocalServer *LocalServerRequest `json:"local_server,omitempty"`
}

type GenesisRequest struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	APIKey   string `json:"api_key"`
	Endpoint string `json:"endpoint"`
}

type SectionState struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Slot     string   `json:"slot"`
	Commands []string `json:"commands"`
	Topics   []string `json:"topics"`
	Entry    string   `json:"entry"`

	Dev bool `json:"dev,omitempty"`

	Plugin string `json:"plugin,omitempty"`

	BuiltIn bool `json:"built_in,omitempty"`

	Views []string `json:"views,omitempty"`

	Address string `json:"address,omitempty"`
}

type ServerMessage struct {
	StructuredOutput json.RawMessage `json:"structured_output,omitempty"`
	RequestErrorCode string          `json:"request_error_code,omitempty"`

	TurnFailure  string                `json:"turn_failure,omitempty"`
	TurnReason   string                `json:"turn_reason,omitempty"`
	TurnProvider string                `json:"turn_provider,omitempty"`
	TurnRef      *interaction.Location `json:"turn_ref,omitempty"`

	PassNow           *PassNowResult           `json:"pass_now,omitempty"`
	InteractionWindow *interaction.WindowState `json:"interaction_window,omitempty"`

	ChatRecording     *ChatRecording    `json:"chat_recording,omitempty"`
	InteractionPage   *interaction.Page `json:"interaction_page,omitempty"`
	InteractionReason string            `json:"interaction_reason,omitempty"`
	MailRepair        *MailRepairState  `json:"mail_repair,omitempty"`
	Messages          *MessagesState    `json:"messages,omitempty"`
	PublicName        *PublicNameState  `json:"public_name,omitempty"`
	RequestID         string            `json:"request_id,omitempty"`
	Type              string            `json:"type"`

	BeliefTrail *BeliefTrail     `json:"belief_trail,omitempty"`
	TurnActive  bool             `json:"turn_active,omitempty"`
	Message     string           `json:"message,omitempty"`
	Stats       *StatsResponse   `json:"stats,omitempty"`
	Outbox      []OutboxItem     `json:"outbox,omitempty"`
	Asks        []AskView        `json:"asks,omitempty"`
	Device      *DeviceCodeView  `json:"device,omitempty"`
	Projects    []ProjectState   `json:"projects,omitempty"`
	Sandbox     *SandboxState    `json:"sandbox,omitempty"`
	Work        *WorkState       `json:"work,omitempty"`
	Workspace   *WorkspaceState  `json:"workspace,omitempty"`
	History     []HistoryTurn    `json:"history,omitempty"`
	Tools       []ToolState      `json:"tools,omitempty"`
	Identity    *IdentityState   `json:"identity,omitempty"`
	Query       string           `json:"query,omitempty"`
	Continuity  *ContinuityState `json:"continuity,omitempty"`
	Config      *ConfigState     `json:"config,omitempty"`

	SettingChoices *SettingChoicesReply `json:"setting_choices,omitempty"`
	Providers      []ProviderInfo       `json:"providers,omitempty"`

	BrokenProviders          []BrokenProviderInfo `json:"broken_providers,omitempty"`
	ProvidersError           string               `json:"providers_error,omitempty"`
	ProvidersUnchecked       bool                 `json:"providers_unchecked,omitempty"`
	SkipSignInWithValidToken *bool                `json:"skip_signin_with_valid_token,omitempty"`
	SignInURL                string               `json:"signin_url,omitempty"`
	Backups                  *ContinuityReply     `json:"backups,omitempty"`
	RestoreNew               *RestoreNewReply     `json:"restore_new,omitempty"`
	Update                   *UpdateState         `json:"update,omitempty"`
	Provider                 string               `json:"provider,omitempty"`
	ModelList                []string             `json:"model_list,omitempty"`
	SpeechLists              *SpeechLists         `json:"speech_lists,omitempty"`

	NeedsKey bool `json:"needs_key,omitempty"`

	KeyRefused bool `json:"key_refused,omitempty"`

	AccessCode *AccessCodeState `json:"access_code,omitempty"`

	Pending []string `json:"pending,omitempty"`
	Kind    string   `json:"kind,omitempty"`
	Name    string   `json:"name,omitempty"`
	Args    string   `json:"args,omitempty"`

	Role   string `json:"role,omitempty"`
	Stream bool   `json:"stream,omitempty"`
	Done   bool   `json:"done,omitempty"`

	Sections []SectionState  `json:"sections,omitempty"`
	Layout   json.RawMessage `json:"layout,omitempty"`
	Theme    json.RawMessage `json:"theme,omitempty"`

	Draft *DraftView `json:"draft,omitempty"`

	Overlays []OverlayEvent `json:"overlays,omitempty"`

	Token uint64   `json:"token,omitempty"`
	Paths []string `json:"paths,omitempty"`

	LogsList []LogFileState `json:"logs_list,omitempty"`
	LogsTail *LogTailState  `json:"logs_tail,omitempty"`

	Spend *SpendView `json:"spend,omitempty"`

	VoiceSession *VoiceSessionState `json:"voice_session,omitempty"`
	VoiceEvent   *VoiceEvent        `json:"voice_event,omitempty"`
	VoiceReply   *VoiceReplyRef     `json:"voice_reply,omitempty"`
	VoiceHush    *VoiceHush         `json:"voice_hush,omitempty"`

	PluginStored *PluginStoredPage `json:"plugin_stored,omitempty"`

	LocalModels *LocalModelState   `json:"local_models,omitempty"`
	LocalFound  []LocalServerFound `json:"local_found,omitempty"`
}

type PassNowResult struct {
	Moved   bool   `json:"moved"`
	Reason  string `json:"reason"`
	AskedAt string `json:"asked_at,omitempty"`
}

type LogFileState struct {
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	ModAt string `json:"mod_at"`
}

type LogTailState struct {
	Name  string   `json:"name"`
	Lines []string `json:"lines"`
}
