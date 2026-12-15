package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
)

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
	if parsed.CatalogVersion != "2026-12-14.1" {
		t.Fatalf("catalog_version = %q", parsed.CatalogVersion)
	}
	if parsed.ManifestSource != "embedded" {
		t.Fatalf("manifest_source = %q", parsed.ManifestSource)
	}
	opus := findPrice(t, parsed.Models, "claude-opus-4.7")
	if opus.CostInputPerM != 15 || opus.CostOutputPerM != 75 {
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
	if row.ID != "example-model" || row.CostInputPerM != 1.25 || row.CostOutputPerM != 3.5 {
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
