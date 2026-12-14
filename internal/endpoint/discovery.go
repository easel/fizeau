package endpoint

import (
	"context"
	"errors"
	"time"
)

type ModelSnapshot struct {
	CapturedAt      time.Time
	Models          []string
	ReasoningLevels []string
	Source          string
}

type Discovery struct {
	DiscoverOpenAI func(context.Context, string, string) ([]string, error)
	SnapshotSource func(string) (ModelSnapshot, error)
}

func (d Discovery) Models(ctx context.Context, baseURL, apiKey string) ([]string, error) {
	if d.DiscoverOpenAI == nil {
		return nil, errors.New("HTTP model discovery is not configured")
	}
	return d.DiscoverOpenAI(ctx, baseURL, apiKey)
}

func (d Discovery) Snapshot(target string) (ModelSnapshot, error) {
	if d.SnapshotSource == nil {
		return ModelSnapshot{}, errors.New("embedded model discovery is not supported; harness discovery is live-only via PTY")
	}
	return d.SnapshotSource(target)
}
