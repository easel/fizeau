package modelcatalog

import (
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// CalibrationRecord describes measurements of a model on a particular benchmark suite.
type CalibrationRecord struct {
	ModelID           string                `json:"model_id" yaml:"model_id"`
	QuantLabel        string                `json:"quant_label,omitempty" yaml:"quant_label,omitempty"`
	Quality           float64               `json:"quality" yaml:"quality"`
	NGraded           int                   `json:"n_graded" yaml:"n_graded"`
	SpeedTokensPerSec float64               `json:"speed_tokens_per_sec,omitempty" yaml:"speed_tokens_per_sec,omitempty"`
	Suite             string                `json:"suite" yaml:"suite"`
	CapturedAt        time.Time             `json:"captured_at" yaml:"captured_at"`
	Method            string                `json:"method" yaml:"method"`
	Power             float64               `json:"power,omitempty" yaml:"power,omitempty"`
	Axes              map[string]*float64   `json:"axes,omitempty" yaml:"axes,omitempty"`
	AxisCoverage      string                `json:"axis_coverage,omitempty" yaml:"axis_coverage,omitempty"`
	Telemetry         *CalibrationTelemetry `json:"telemetry,omitempty" yaml:"telemetry,omitempty"`
	EvidenceRunIDs    []string              `json:"evidence_run_ids,omitempty" yaml:"evidence_run_ids,omitempty"`
}

// CalibrationTelemetry uses null for an unreported measurement.
type CalibrationTelemetry struct {
	TTFTP50MS           *float64 `json:"ttft_p50_ms" yaml:"ttft_p50_ms"`
	DecodeTPSP50        *float64 `json:"decode_tps_p50" yaml:"decode_tps_p50"`
	CacheHitRate        *float64 `json:"cache_hit_rate" yaml:"cache_hit_rate"`
	ReasoningTokenShare *float64 `json:"reasoning_token_share" yaml:"reasoning_token_share"`
}

// ApplyCalibration merges timestamped benchmark measurements into a manifest.
// Each model retains the latest evidence for each suite and quantization.
func ApplyCalibration(data []byte, records []CalibrationRecord) ([]byte, error) {
	catalog, err := loadManifest(data, "calibration input")
	if err != nil {
		return nil, err
	}
	updates := make(map[string]map[string]any)
	for _, record := range records {
		record.ModelID = strings.TrimSpace(record.ModelID)
		record.QuantLabel = strings.TrimSpace(record.QuantLabel)
		record.Suite = strings.TrimSpace(record.Suite)
		record.CapturedAt = record.CapturedAt.UTC()
		if len(record.Axes) == 0 {
			record.Axes = nil
		}
		if len(record.EvidenceRunIDs) == 0 {
			record.EvidenceRunIDs = nil
		}
		entry, ok := catalog.manifest.Models[record.ModelID]
		if !ok {
			return nil, fmt.Errorf("calibration: unknown model %q", record.ModelID)
		}
		if record.Suite == "" || record.CapturedAt.IsZero() || record.Method != "empirical_calibration" ||
			record.NGraded <= 0 || !finiteNonnegative(record.Quality) || !finiteNonnegative(record.SpeedTokensPerSec) {
			return nil, fmt.Errorf("calibration: invalid measurement for %q in suite %q", record.ModelID, record.Suite)
		}
		index := slices.IndexFunc(entry.Calibration, func(existing CalibrationRecord) bool {
			return existing.Suite == record.Suite && existing.QuantLabel == record.QuantLabel
		})
		switch {
		case index < 0:
			entry.Calibration = append(entry.Calibration, record)
		case record.CapturedAt.After(entry.Calibration[index].CapturedAt):
			entry.Calibration[index] = record
		default:
			existing := entry.Calibration[index]
			if record.CapturedAt.Equal(existing.CapturedAt) {
				existing.CapturedAt = existing.CapturedAt.UTC()
				if !reflect.DeepEqual(record, existing) {
					return nil, fmt.Errorf("calibration: conflicting measurements for %q in suite %q at %s", record.ModelID, record.Suite, record.CapturedAt)
				}
			}
			continue
		}
		catalog.manifest.Models[record.ModelID] = entry
		updates[record.ModelID] = map[string]any{"calibration": entry.Calibration}
	}
	return updateCalibrationManifest(data, updates)
}

// Edit only the calibration fields so explicit zero prices and other catalog
// metadata survive a bundle build.
func updateCalibrationManifest(data []byte, updates map[string]map[string]any) ([]byte, error) {
	if len(updates) == 0 {
		return data, nil
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	models := yamlMappingValue(doc.Content[0], "models")
	for id, fields := range updates {
		model := yamlMappingValue(models, id)
		if model == nil {
			return nil, fmt.Errorf("calibration: model %q must be an explicit mapping", id)
		}
		if model.Kind == yaml.AliasNode {
			alias := *model
			*model = yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{
				{Kind: yaml.ScalarNode, Tag: "!!merge", Value: "<<"}, &alias,
			}}
		} else if model.ShortTag() == "!!null" {
			model.Kind, model.Tag, model.Value = yaml.MappingNode, "!!map", ""
		}
		var encoded yaml.Node
		if err := encoded.Encode(fields); err != nil {
			return nil, err
		}
		for i := 0; i < len(encoded.Content); i += 2 {
			key, value := encoded.Content[i], encoded.Content[i+1]
			if existing := yamlMappingValue(model, key.Value); existing != nil {
				value.HeadComment = existing.HeadComment
				value.LineComment = existing.LineComment
				value.FootComment = existing.FootComment
				*existing = *value
			} else {
				model.Content = append(model.Content, key, value)
			}
		}
	}
	return yaml.Marshal(&doc)
}

func yamlMappingValue(mapping *yaml.Node, key string) *yaml.Node {
	if mapping == nil || mapping.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i+1]
		}
	}
	return nil
}

func finiteNonnegative(value float64) bool {
	return value >= 0 && !math.IsInf(value, 0)
}
