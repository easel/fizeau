package fizeau_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	fizeau "github.com/easel/fizeau"
)

type statusQuotaWindowFixture struct {
	Name          string  `json:"name"`
	LimitID       string  `json:"limit_id,omitempty"`
	WindowMinutes int     `json:"window_minutes"`
	UsedPercent   float64 `json:"used_percent"`
	State         string  `json:"state"`
}

type statusAccountFixture struct {
	Email    string `json:"email,omitempty"`
	PlanType string `json:"plan_type,omitempty"`
	OrgName  string `json:"org_name,omitempty"`
}

type statusClaudeQuotaFixture struct {
	CapturedAt        time.Time                  `json:"captured_at"`
	FiveHourRemaining int                        `json:"five_hour_remaining"`
	FiveHourLimit     int                        `json:"five_hour_limit"`
	WeeklyRemaining   int                        `json:"weekly_remaining"`
	WeeklyLimit       int                        `json:"weekly_limit"`
	Windows           []statusQuotaWindowFixture `json:"windows,omitempty"`
	Source            string                     `json:"source"`
	Account           *statusAccountFixture      `json:"account,omitempty"`
}

type statusQuotaFixture struct {
	CapturedAt time.Time                  `json:"captured_at"`
	Windows    []statusQuotaWindowFixture `json:"windows"`
	Source     string                     `json:"source"`
	Account    *statusAccountFixture      `json:"account,omitempty"`
}

func TestReferenceConsumerDoctorReportUsesServiceStatus(t *testing.T) {
	svc := newProviderFacade(t, &providerFacadeConfig{
		providers: map[string]fizeau.ServiceProviderEntry{
			"openrouter": {Type: "openrouter", BaseURL: "http://127.0.0.1:1/v1", Model: "model-a"},
		},
		names:       []string{"openrouter"},
		defaultName: "openrouter",
	})

	providers, err := svc.ListProviders(context.Background())
	if err != nil {
		t.Fatalf("ListProviders: %v", err)
	}
	routes, err := svc.RouteStatus(context.Background())
	if err != nil {
		t.Fatalf("RouteStatus: %v", err)
	}

	var report strings.Builder
	for _, provider := range providers {
		report.WriteString(provider.Name)
		report.WriteString(":")
		report.WriteString(provider.EndpointStatus[0].Status)
		report.WriteString("\n")
	}
	for _, route := range routes.Routes {
		report.WriteString(route.Model)
		report.WriteString(":")
		report.WriteString(route.Strategy)
		report.WriteString("\n")
	}
	if got := report.String(); !strings.Contains(got, "openrouter:") || !strings.Contains(got, "model-a:auto") {
		t.Fatalf("doctor report missing service data: %q", got)
	}
}

type statusConfig struct {
	sessionLogDir string
}

func (*statusConfig) ProviderNames() []string { return nil }
func (*statusConfig) DefaultProviderName() string {
	return ""
}
func (*statusConfig) Provider(string) (fizeau.ServiceProviderEntry, bool) {
	return fizeau.ServiceProviderEntry{}, false
}
func (*statusConfig) HealthCooldown() time.Duration { return 0 }
func (*statusConfig) WorkDir() string               { return "" }
func (c *statusConfig) SessionLogDir() string       { return c.sessionLogDir }

func newStatusFacade(t *testing.T, config *statusConfig) fizeau.FizeauService {
	t.Helper()
	svc, err := fizeau.New(fizeau.ServiceOptions{
		ServiceConfig:       config,
		QuotaRefreshContext: canceledPublicRefreshContext(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return svc
}

func isolateStatusHome(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, ".state"))
}

func writeStatusJSONFixture(t *testing.T, path string, fixture any) {
	t.Helper()
	payload, err := json.MarshalIndent(fixture, "", "  ")
	if err != nil {
		t.Fatalf("marshal status fixture: %v", err)
	}
	payload = append(payload, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("mkdir status fixture: %v", err)
	}
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatalf("write status fixture: %v", err)
	}
}

func writePublicUsageSession(t *testing.T, logDir, sessionID string, startAt time.Time, start fizeau.SessionStartData, end fizeau.SessionEndData) {
	t.Helper()
	logger := fizeau.NewSessionLogger(logDir, sessionID)
	startEvent := fizeau.NewSessionEvent(sessionID, 0, fizeau.EventSessionStart, start)
	startEvent.Timestamp = startAt
	logger.Write(startEvent)
	endEvent := fizeau.NewSessionEvent(sessionID, 1, fizeau.EventSessionEnd, end)
	endEvent.Timestamp = startAt.Add(time.Second)
	logger.Write(endEvent)
	if err := logger.Close(); err != nil {
		t.Fatal(err)
	}
}

func publicUsageCostPtr(value float64) *float64 {
	return &value
}

func findPublicHarnessInfo(infos []fizeau.HarnessInfo, name string) *fizeau.HarnessInfo {
	for i := range infos {
		if infos[i].Name == name {
			return &infos[i]
		}
	}
	return nil
}

func findPublicUsageWindow(windows []fizeau.UsageWindow, name string) *fizeau.UsageWindow {
	for i := range windows {
		if windows[i].Name == name {
			return &windows[i]
		}
	}
	return nil
}
