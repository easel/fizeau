package layerimports

import (
	"encoding/json"
	"io"
	"os/exec"
	"strings"
	"testing"
)

const module = "github.com/easel/fizeau/"

type layer uint8

const (
	other layer = iota
	routing
	native
	wrappers
)

func classify(importPath string) layer {
	path, local := strings.CutPrefix(importPath, module)
	if !local {
		return other
	}
	root, _, _ := strings.Cut(strings.TrimPrefix(path, "internal/"), "/")
	switch root {
	case "catalog", "catalogdist", "routing", "modelcatalog", "modeleligibility", "modelmatch", "modelregistry", "modelsnapshot", "quota", "routehealth", "routingquality":
		return routing
	case "core", "sdk", "provider", "tool", "fiztools", "compaction", "compactionctx", "session", "sessionlog", "telemetry":
		return native
	case "harnesses", "pty", "ptytest", "agentcli", "occompat", "picompat":
		return wrappers
	}
	return other
}

func TestProductionLayers(t *testing.T) {
	cmd := exec.Command("go", "list", "-json", "./...")
	cmd.Dir = "../../.."
	data, err := cmd.Output()
	if ee, ok := err.(*exec.ExitError); ok {
		t.Fatalf("go list: %v\n%s", ee, ee.Stderr)
	}
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	for {
		var pkg struct {
			ImportPath string
			Deps       []string
		}
		err := decoder.Decode(&pkg)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		from := classify(pkg.ImportPath)
		if from != routing && from != native {
			continue
		}
		for _, dependency := range pkg.Deps {
			to := classify(dependency)
			if to == wrappers || (from == routing && to == native) {
				t.Errorf("%s depends on %s across layer boundary", pkg.ImportPath, dependency)
			}
		}
	}
}
