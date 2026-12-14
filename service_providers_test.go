package fizeau

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// fakeServiceConfig implements ServiceConfig for tests.
type fakeServiceConfig struct {
	providers      map[string]ServiceProviderEntry
	names          []string
	defaultName    string
	healthCooldown time.Duration
	workDir        string
}

func (f *fakeServiceConfig) ProviderNames() []string     { return f.names }
func (f *fakeServiceConfig) DefaultProviderName() string { return f.defaultName }
func (f *fakeServiceConfig) Provider(name string) (ServiceProviderEntry, bool) {
	e, ok := f.providers[name]
	return e, ok
}
func (f *fakeServiceConfig) HealthCooldown() time.Duration { return f.healthCooldown }
func (f *fakeServiceConfig) WorkDir() string               { return f.workDir }
func (f *fakeServiceConfig) SessionLogDir() string {
	if f.workDir == "" {
		return ""
	}
	return filepath.Join(f.workDir, ".fizeau", "sessions")
}

func TestListProviders_NoServiceConfig(t *testing.T) {
	svc := newTestService(t, ServiceOptions{})
	_, err := svc.ListProviders(context.Background())
	if err == nil {
		t.Fatal("expected error when ServiceConfig is nil")
	}
}

func TestHealthCheck_NoServiceConfig(t *testing.T) {
	svc := newTestService(t, ServiceOptions{})
	err := svc.HealthCheck(context.Background(), HealthTarget{Type: "provider", Name: "x"})
	if err == nil {
		t.Fatal("expected error when ServiceConfig is nil")
	}
}

// TestHealthCheck_ClaudeRefreshesQuotaWhenStale verifies that HealthCheck
// triggers a quota cache refresh when the cached snapshot is older than
// default quota refresh debounce (15m).
