package dto

import "time"

// AI checks (docs/architecture/m6-design.md §6, §7): the streamer's settings and rules, how
// much is used, and the operator's switches and title imports.

// AISettings answers GET /api/v1/ai/settings and is the body of its PUT. Version works like
// Settings.Version: a PUT with an older one answers 409 conflict with the current one in seq.
type AISettings struct {
	Version int  `json:"version"`
	On      bool `json:"on"`
	// A score from AddFrom up adds the bid to the wheel, one up to RejectUpTo suggests a
	// refund: 1 ≤ rejectUpTo < addFrom ≤ 10.
	AddFrom    int   `json:"addFrom"`
	RejectUpTo int   `json:"rejectUpTo"`
	MinAmount  int64 `json:"minAmount"` // smaller bids are not checked; 0 = every bid
	// AutoRefund refunds clear rejections without a person.
	AutoRefund bool `json:"autoRefund"`
}

// AIStatus answers GET /api/v1/ai/status.
type AIStatus struct {
	// Available: the operator switched AI checks on and a provider is configured. When false
	// the app shows nothing about AI.
	Available bool `json:"available"`
	InPlan    bool `json:"inPlan"` // the streamer's plan has AI checks
	// AutoRefund: the operator allows automatic refunds.
	AutoRefund bool `json:"autoRefund"`
	Used       int  `json:"used"`
	Total      int  `json:"total"`
	// ResetsAt is when Used starts again from 0; absent for a trial, whose total is for good.
	ResetsAt *time.Time `json:"resetsAt,omitempty"`
}

// AIRule is one rule in the streamer's own words.
type AIRule struct {
	ID   string `json:"id"`   // made by the client, 1–40 of [A-Za-z0-9_-], unique in the list
	Text string `json:"text"` // 1–200 characters
	Hard bool   `json:"hard"` // must be met
	// Weight is 1–10 for a preference (hard = false) and 0 for a hard rule.
	Weight int `json:"weight"`
}

// AIRules answers GET /api/v1/ai/rules/{kind} (games | movies | series | anime) and is the
// body of its PUT, which reads only version and rules. A moderator with Review AI adds
// ?streamer=<user id>.
type AIRules struct {
	Kind    string   `json:"kind"`
	Version int      `json:"version"`
	Rules   []AIRule `json:"rules"` // at most 20
	// Hash equals BidCheck.rulesHash of the bids checked by exactly these rules.
	Hash string `json:"hash"`
}

// Operator switches (AdminFeature.Name).
const (
	FeatureAI           = "ai"           // AI checks, for everyone
	FeatureAIAutoRefund = "aiAutoRefund" // automatic refunds by AI, for everyone
)

// Title sources (AdminImport.Source).
const (
	ImportWikidata = "wikidata"
	ImportSteam    = "steam"
)

// AdminFeature is one switch. Without a change so far it is off.
type AdminFeature struct {
	Name      string     `json:"name"` // ai | aiAutoRefund
	On        bool       `json:"on"`
	ChangedAt *time.Time `json:"changedAt,omitempty"`
	ChangedBy string     `json:"changedBy,omitempty"` // display name
}

// AdminImport is the state of one title source.
type AdminImport struct {
	Source string `json:"source"` // wikidata | steam
	// Ready: its setting (CATALOG_CONTACT_URL or STEAM_API_KEY) is present.
	Ready bool `json:"ready"`
	// State: idle | queued | running | stopped (unfinished: a start continues it).
	State string `json:"state"`
	// Done of Total titles are read in the current or last run; Total 0 = not known.
	Done       int        `json:"done"`
	Total      int        `json:"total"`
	Titles     int        `json:"titles"` // titles in the catalogue from this source
	StartedAt  *time.Time `json:"startedAt,omitempty"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
}

// AdminFeatures answers GET /admin/api/features and every change below it.
type AdminFeatures struct {
	Features []AdminFeature `json:"features"`
	// Providers with a key, the one asked first at the start: anthropic | openai.
	Providers []string `json:"providers"`
	// Spending of all AI checks today (UTC), in millionths of a US dollar.
	SpentTodayMicros int64         `json:"spentTodayMicros"`
	DailyCapMicros   int64         `json:"dailyCapMicros"`
	Imports          []AdminImport `json:"imports"`
}

// AdminFeatureChange is the body of PUT /admin/api/features/{name}. The import buttons are
// POST /admin/api/imports/{source}/start and /stop, without a body.
type AdminFeatureChange struct {
	On bool `json:"on"`
}
