package execmodel

import (
	"context"
	"time"
)

// QuotaWindow captures one quota window (e.g. 5h, weekly, model-specific).
type QuotaWindow struct {
	Name          string  `json:"name"`               // e.g. "5h", "7d", "spark"
	LimitID       string  `json:"limit_id,omitempty"` // provider limit_id
	LimitName     string  `json:"limit_name,omitempty"`
	WindowMinutes int     `json:"window_minutes"`
	UsedPercent   float64 `json:"used_percent"`
	ResetsAt      string  `json:"resets_at,omitempty"`      // human-readable
	ResetsAtUnix  int64   `json:"resets_at_unix,omitempty"` // unix timestamp
	State         string  `json:"state"`
}

// QuotaStateValue is the normalized state enumeration consumed by
// CONTRACT-004 sub-interfaces. Only QuotaOK and QuotaStale carry
// routing-usable signal; other values MUST NOT result in
// RoutingPreferenceAvailable.
type QuotaStateValue string

const (
	QuotaOK              QuotaStateValue = "ok"
	QuotaStale           QuotaStateValue = "stale"
	QuotaBlocked         QuotaStateValue = "blocked"
	QuotaUnavailable     QuotaStateValue = "unavailable"
	QuotaUnauthenticated QuotaStateValue = "unauthenticated"
	QuotaUnknown         QuotaStateValue = "unknown"
)

// RoutingPreference is the routing layer's consumable signal indicating
// whether a harness should be preferred given its current quota evidence.
// It is an internal routing signal — never projected into the public
// CONTRACT-003 surface.
type RoutingPreference int

const (
	RoutingPreferenceUnknown RoutingPreference = iota
	RoutingPreferenceAvailable
	RoutingPreferenceBlocked
)

// QuotaStatus is the universal quota report defined by CONTRACT-004.
// Each harness's private snapshot type projects into this; the private
// snapshot is never exposed across package boundaries.
type QuotaStatus struct {
	// Source identifies how the underlying evidence was captured:
	// "pty", "cache", "session-token-count", "cli", "api".
	Source string

	// CapturedAt is when the underlying evidence was observed (not when
	// this status struct was assembled).
	CapturedAt time.Time

	// Fresh reports whether CapturedAt is within QuotaFreshness() at the
	// time of the call.
	Fresh bool

	// Age is now - CapturedAt at the time of the call.
	Age time.Duration

	// State is the normalized state. Only QuotaOK and QuotaStale carry
	// routing-usable signal.
	State QuotaStateValue

	// Windows captures per-window evidence (5h, weekly, tier-specific).
	// Authoritative for any structured fact the routing layer or
	// operator surfaces consume — including tier breakdowns.
	Windows []QuotaWindow

	// Account is the account/plan/auth evidence captured alongside
	// quota. Nil when the harness has no concept of account or when
	// account evidence is delivered through AccountHarness only.
	Account *AccountSnapshot

	// RoutingPreference indicates whether the routing layer should
	// prefer this harness given the current evidence.
	RoutingPreference RoutingPreference

	// Reason is a short human-readable explanation of State and
	// RoutingPreference — surfaced in operator views and routing logs.
	Reason string

	// Detail is harness-specific opaque metadata for diagnostic display
	// only. Service code MAY surface it verbatim in operator views;
	// service code MUST NOT branch on its keys or values for routing
	// decisions.
	Detail map[string]string
}

// AccountSnapshot is the universal account/auth report defined by
// CONTRACT-004. Projects onto the public AccountStatus type defined in
// CONTRACT-003.
type AccountSnapshot struct {
	Authenticated   bool
	Unauthenticated bool
	Email           string
	PlanType        string
	OrgName         string
	Source          string // file path, env var name, "cache", "cli"
	CapturedAt      time.Time
	Fresh           bool
	Detail          string // free-form diagnostic detail
}

// QuotaProbe reads and refreshes provider quota evidence.
type QuotaProbe interface {
	QuotaStatus(context.Context, time.Time) (QuotaStatus, error)
	RefreshQuota(context.Context) (QuotaStatus, error)
	QuotaFreshness() time.Duration
}

// AccountProbe reads and refreshes provider account evidence.
type AccountProbe interface {
	AccountStatus(context.Context, time.Time) (AccountSnapshot, error)
	RefreshAccount(context.Context) (AccountSnapshot, error)
	AccountFreshness() time.Duration
}
