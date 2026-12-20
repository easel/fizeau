package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/easel/fizeau/catalog"
	"github.com/stretchr/testify/require"
)

func TestBuildAppliesFizbenchJSONPatch(t *testing.T) {
	dir := t.TempDir()
	manifest := filepath.Join(dir, "manifest.yaml")
	patch := filepath.Join(dir, "patch.json")
	output := filepath.Join(dir, "bundle")
	require.NoError(t, os.WriteFile(manifest, []byte(`version: 5
catalog_version: test
policies:
  default: {min_power: 1, max_power: 10}
models:
  test-model: {power: 5, cost_input_per_m: 0}
`), 0o600))
	require.NoError(t, os.WriteFile(patch, []byte(`{
		"manifest_version": 5,
		"catalog_version": "2026-01-02",
		"patches": [{
			"model": "test-model",
			"power": 7,
			"power_provenance": {
				"method": "fizbench-calibrate/v1",
				"benchmarks": {
					"agent_loop": 80, "coding": 75, "long_context": 80,
					"math": 85, "reasoning": 90, "tool_use": 80
				},
				"recency": "2026-01-02",
				"deployment_class": "hosted",
				"cost_input_per_m": null,
				"cost_output_per_m": null,
				"override_reason": null
			},
			"benchmark_as_of": "2026-01-02"
		}]
	}`), 0o600))
	require.Zero(t, run([]string{"--manifest", manifest, "--calibration-patch", patch, "--out", output}))
	for _, channel := range []string{"stable", filepath.Join("versions", "test")} {
		cat, err := catalog.Load(catalog.LoadOptions{
			ManifestPath: filepath.Join(output, channel, "models.yaml"), RequireExternal: true,
		})
		require.NoError(t, err)
		row, ok := cat.LookupModel("test-model")
		require.True(t, ok)
		require.Equal(t, 7, row.Power)
		require.Equal(t, "fizbench-calibrate/v1", row.PowerProvenance.Method)
	}
}

func TestPrices_EmbeddedCatalog(t *testing.T) {
	var buf bytes.Buffer
	doc, err := loadPriceDocument("")
	if err != nil {
		t.Fatal(err)
	}
	if err := writePriceDocument(&buf, doc); err != nil {
		t.Fatal(err)
	}
	if code := runPricesQuiet(t, nil); code != 0 {
		t.Fatalf("prices exit = %d", code)
	}

	var parsed priceDocument
	if err := json.Unmarshal(buf.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.CatalogVersion != "2026-12-20.1" {
		t.Fatalf("catalog_version = %q", parsed.CatalogVersion)
	}
	if parsed.ManifestSource != "embedded" {
		t.Fatalf("manifest_source = %q", parsed.ManifestSource)
	}
	opus := findPrice(t, parsed.Models, "claude-opus-4.7")
	if opus.CostInputPerM == nil || *opus.CostInputPerM != 15 || opus.CostOutputPerM == nil || *opus.CostOutputPerM != 75 {
		t.Fatalf("opus price = %v/%v", opus.CostInputPerM, opus.CostOutputPerM)
	}
	if opus.Fast || opus.ExactPinOnly {
		t.Fatalf("opus eligibility = fast:%v exact:%v", opus.Fast, opus.ExactPinOnly)
	}
	var provenance struct {
		Method string `json:"method"`
	}
	if err := json.Unmarshal(opus.PowerProvenance, &provenance); err != nil {
		t.Fatal(err)
	}
	if provenance.Method != "catalog_bootstrap_cost_recency" {
		t.Fatalf("opus provenance method = %q", provenance.Method)
	}

	fast := findPrice(t, parsed.Models, "grok-4.5-fast")
	if !fast.Fast || !fast.ExactPinOnly {
		t.Fatalf("fast row flags = fast:%v exact:%v", fast.Fast, fast.ExactPinOnly)
	}
}

func TestPrices_ManifestFile(t *testing.T) {
	dir := t.TempDir()
	manifestPath := filepath.Join(dir, "models.yaml")
	body := []byte(`
version: 5
generated_at: 2026-04-10T00:00:00Z
catalog_version: 2026-04-10.1
policies:
  default:
    min_power: 7
    max_power: 8
models:
  example-model:
    family: example
    status: active
    power: 8
    cost_input_per_mtok: 1.25
    cost_output_per_m: 3.5
    power_provenance:
      method: fixture
      recency: "2026-04-10"
`)
	if err := os.WriteFile(manifestPath, body, 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := loadPriceDocument(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if doc.CatalogVersion != "2026-04-10.1" || doc.ManifestSource != manifestPath {
		t.Fatalf("meta = %+v", doc)
	}
	if len(doc.Models) != 1 {
		t.Fatalf("models = %d", len(doc.Models))
	}
	row := doc.Models[0]
	if row.ID != "example-model" || row.CostInputPerM == nil || *row.CostInputPerM != 1.25 || row.CostOutputPerM == nil || *row.CostOutputPerM != 3.5 {
		t.Fatalf("row = %+v", row)
	}
	var provenance struct {
		Method  string `json:"method"`
		Recency string `json:"recency"`
	}
	if err := json.Unmarshal(row.PowerProvenance, &provenance); err != nil {
		t.Fatal(err)
	}
	if provenance.Method != "fixture" || provenance.Recency != "2026-04-10" {
		t.Fatalf("provenance = %+v", provenance)
	}
}

func TestPrices_OmitsAbsentPrices(t *testing.T) {
	dir := t.TempDir()
	manifestPath := filepath.Join(dir, "models.yaml")
	body := []byte(`
version: 5
generated_at: 2026-04-10T00:00:00Z
catalog_version: 2026-04-10.1
policies:
  default:
    min_power: 7
    max_power: 8
models:
  unpriced-model:
    family: example
    status: active
    power: 8
  free-model:
    family: example
    status: active
    power: 8
    cost_input_per_m: 0
    cost_output_per_m: 0
    cost_cache_read_per_m: 0
    cost_cache_write_per_m: 0
    cost_input_per_mtok: 9
  aliased-model:
    family: example
    status: active
    power: 8
    cost_input_per_mtok: 1.25
    cost_output_per_mtok: 3.5
`)
	if err := os.WriteFile(manifestPath, body, 0o644); err != nil {
		t.Fatal(err)
	}
	rows := priceJSONRows(t, manifestPath)
	assertPricesOmitted(t, rows["unpriced-model"])
	free := rows["free-model"]
	for _, key := range priceKeys {
		got, ok := free[key]
		if !ok {
			t.Fatalf("free %s omitted, want explicit 0", key)
		}
		if got != 0.0 {
			t.Fatalf("free %s = %v, want 0", key, got)
		}
	}
	aliased := rows["aliased-model"]
	if aliased["cost_input_per_m"] != 1.25 || aliased["cost_output_per_m"] != 3.5 {
		t.Fatalf("aliased prices = %v", aliased)
	}
	if _, ok := aliased["cost_cache_read_per_m"]; ok {
		t.Fatalf("aliased cache read = %v, want omitted", aliased["cost_cache_read_per_m"])
	}
	if _, ok := aliased["cost_cache_write_per_m"]; ok {
		t.Fatalf("aliased cache write = %v, want omitted", aliased["cost_cache_write_per_m"])
	}

	embedded := priceJSONRows(t, "")
	neon := embedded["gemini-4-neon"]
	if neon["cost_input_per_m"] != 3.0 || neon["cost_output_per_m"] != 15.0 || neon["cost_cache_read_per_m"] != 0.15 {
		t.Fatalf("neon prices = %v", neon)
	}
	if _, ok := neon["cost_cache_write_per_m"]; ok {
		t.Fatalf("neon cache write = %v, want omitted", neon["cost_cache_write_per_m"])
	}
	opus := embedded["claude-opus-4.7"]
	if opus["cost_input_per_m"] != 15.0 || opus["cost_output_per_m"] != 75.0 {
		t.Fatalf("opus prices = %v", opus)
	}
}

func priceJSONRows(t *testing.T, manifestPath string) map[string]map[string]any {
	t.Helper()
	doc, err := loadPriceDocument(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := writePriceDocument(&buf, doc); err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Models []map[string]any `json:"models"`
	}
	if err := json.Unmarshal(buf.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	rows := make(map[string]map[string]any, len(parsed.Models))
	for _, row := range parsed.Models {
		id, _ := row["id"].(string)
		rows[id] = row
	}
	return rows
}

var priceKeys = []string{
	"cost_input_per_m",
	"cost_output_per_m",
	"cost_cache_read_per_m",
	"cost_cache_write_per_m",
}

func assertPricesOmitted(t *testing.T, row map[string]any) {
	t.Helper()
	if row == nil {
		t.Fatal("missing price row")
	}
	for _, key := range priceKeys {
		if value, ok := row[key]; ok {
			t.Fatalf("%s = %v, want omitted", key, value)
		}
	}
}

func TestPrices_RejectsExtraArgs(t *testing.T) {
	if code := runPricesQuiet(t, []string{"extra"}); code != 2 {
		t.Fatalf("exit = %d, want 2", code)
	}
}

func runPricesQuiet(t *testing.T, args []string) int {
	t.Helper()
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = write
	code := run(append([]string{"prices"}, args...))
	write.Close()
	os.Stdout = old
	_, _ = io.Copy(io.Discard, read)
	read.Close()
	return code
}

func findPrice(t *testing.T, models []priceModel, id string) priceModel {
	t.Helper()
	for _, model := range models {
		if model.ID == id {
			return model
		}
	}
	t.Fatalf("missing model %s", id)
	return priceModel{}
}
