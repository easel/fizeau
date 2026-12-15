package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"time"

	"github.com/easel/fizeau/catalog"
	"github.com/easel/fizeau/catalogdist"
	"github.com/easel/fizeau/internal/productinfo"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) > 0 && args[0] == "prices" {
		return runPrices(args[1:])
	}
	return runBuild(args)
}

// priceDocument is the runtime-free price and provenance dump.
type priceDocument struct {
	CatalogVersion  string       `json:"catalog_version"`
	ManifestSource  string       `json:"manifest_source"`
	ManifestVersion int          `json:"manifest_version"`
	Models          []priceModel `json:"models"`
}

type priceModel struct {
	ID                 string          `json:"id"`
	CostInputPerM      float64         `json:"cost_input_per_m"`
	CostOutputPerM     float64         `json:"cost_output_per_m"`
	CostCacheReadPerM  float64         `json:"cost_cache_read_per_m"`
	CostCacheWritePerM float64         `json:"cost_cache_write_per_m"`
	Fast               bool            `json:"fast"`
	ExactPinOnly       bool            `json:"exact_pin_only"`
	PowerProvenance    json.RawMessage `json:"power_provenance"`
}

func runPrices(args []string) int {
	fs := flag.NewFlagSet("catalogdist prices", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	manifestPath := fs.String("manifest", "", "Path to catalog models.yaml (default: embedded catalog)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(os.Stderr, "error: unexpected arguments: %s\n", fs.Args())
		return 2
	}
	doc, err := loadPriceDocument(*manifestPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	if err := writePriceDocument(os.Stdout, doc); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	return 0
}

func loadPriceDocument(manifestPath string) (priceDocument, error) {
	var (
		cat *catalog.Catalog
		err error
	)
	if manifestPath == "" {
		cat, err = catalog.Default()
	} else {
		cat, err = catalog.Load(catalog.LoadOptions{
			ManifestPath:    manifestPath,
			RequireExternal: true,
		})
	}
	if err != nil {
		return priceDocument{}, err
	}
	meta := cat.Metadata()
	models := cat.AllModels()
	ids := make([]string, 0, len(models))
	for id := range models {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	rows := make([]priceModel, 0, len(ids))
	for _, id := range ids {
		entry := models[id]
		provenance, err := json.Marshal(entry.PowerProvenance)
		if err != nil {
			return priceDocument{}, fmt.Errorf("encode provenance for %s: %w", id, err)
		}
		rows = append(rows, priceModel{
			ID:                 id,
			CostInputPerM:      firstNonZero(entry.CostInputPerM, entry.CostInputPerMTok),
			CostOutputPerM:     firstNonZero(entry.CostOutputPerM, entry.CostOutputPerMTok),
			CostCacheReadPerM:  entry.CostCacheReadPerM,
			CostCacheWritePerM: entry.CostCacheWritePerM,
			Fast:               entry.Fast,
			ExactPinOnly:       entry.ExactPinOnly,
			PowerProvenance:    provenance,
		})
	}
	return priceDocument{
		CatalogVersion:  meta.CatalogVersion,
		ManifestSource:  meta.ManifestSource,
		ManifestVersion: meta.ManifestVersion,
		Models:          rows,
	}, nil
}

func writePriceDocument(w io.Writer, doc priceDocument) error {
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	_, err = w.Write(data)
	return err
}

func firstNonZero(primary, alternate float64) float64 {
	if primary != 0 {
		return primary
	}
	return alternate
}

func runBuild(args []string) int {
	fs := flag.NewFlagSet("catalogdist", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)

	manifestPath := fs.String("manifest", "", "Path to catalog models.yaml")
	outDir := fs.String("out", "", "Output directory")
	channel := fs.String("channel", "stable", "Channel name")
	publishedAt := fs.String("published-at", "", "RFC3339 published timestamp (defaults to now)")
	minAgentVersion := fs.String("min-agent-version", "", fmt.Sprintf("Minimum compatible %s version", productinfo.BinaryName))
	notes := fs.String("notes", "", "Optional release notes")

	if err := fs.Parse(args); err != nil {
		return 2
	}

	var ts time.Time
	var err error
	if *publishedAt != "" {
		ts, err = time.Parse(time.RFC3339, *publishedAt)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: invalid --published-at: %v\n", err)
			return 2
		}
	}

	index, err := catalogdist.Build(catalogdist.BuildOptions{
		ManifestPath:    *manifestPath,
		OutputDir:       *outDir,
		Channel:         *channel,
		PublishedAt:     ts,
		MinAgentVersion: *minAgentVersion,
		Notes:           *notes,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}

	fmt.Printf("catalog %s published to %s/%s\n", index.CatalogVersion, *outDir, *channel)
	return 0
}
