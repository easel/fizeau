package fizeau

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"testing"

	"github.com/easel/fizeau/internal/harnesses"
	"github.com/easel/fizeau/internal/portableruntime"
)

type portableRuntimeFacadeHarness struct {
	name         string
	contribution harnesses.PortableRuntimeContribution
	assetCalls   int
}

func (*portableRuntimeFacadeHarness) Info() harnesses.HarnessInfo {
	panic("portable preparation must not call Info")
}

func (*portableRuntimeFacadeHarness) HealthCheck(context.Context) error {
	panic("portable preparation must not call HealthCheck")
}

func (*portableRuntimeFacadeHarness) Execute(context.Context, harnesses.ExecuteRequest) (<-chan harnesses.Event, error) {
	panic("portable preparation must not execute a harness")
}

func (h *portableRuntimeFacadeHarness) PortableRuntimeStructure() harnesses.PortableRuntimeStructure {
	return harnesses.PortableRuntimeStructure{
		Name:      h.name,
		Transport: harnesses.PortableRuntimeTransportSubprocess,
		Mode:      harnesses.PortableRuntimeStructuralUnpinned,
	}
}

func (h *portableRuntimeFacadeHarness) PortableRuntimeAssets(context.Context, harnesses.PortableRuntimeTarget) (harnesses.PortableRuntimeContribution, error) {
	h.assetCalls++
	return h.contribution, nil
}

type portableRuntimeSentinel struct{}

func (*portableRuntimeSentinel) Info() harnesses.HarnessInfo {
	panic("portable inventory must not call Info")
}
func (*portableRuntimeSentinel) HealthCheck(context.Context) error {
	panic("portable inventory must not call HealthCheck")
}
func (*portableRuntimeSentinel) Execute(context.Context, harnesses.ExecuteRequest) (<-chan harnesses.Event, error) {
	panic("portable inventory must not call Execute")
}
func (*portableRuntimeSentinel) PortableRuntimeStructure() harnesses.PortableRuntimeStructure {
	return harnesses.PortableRuntimeStructure{
		Name:      "codex",
		Transport: harnesses.PortableRuntimeTransportSubprocess,
		Mode:      harnesses.PortableRuntimeStructuralUnpinned,
	}
}

func TestPortableRuntimeFacadePreparationStaysRouteNeutral(t *testing.T) {
	parsed, err := parser.ParseFile(token.NewFileSet(), "service_portable_runtime.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var method *ast.FuncDecl
	for _, declaration := range parsed.Decls {
		candidate, ok := declaration.(*ast.FuncDecl)
		if ok && candidate.Recv != nil && candidate.Name.Name == "PreparePortableRuntime" {
			method = candidate
			break
		}
	}
	if method == nil {
		t.Fatal("PreparePortableRuntime receiver not found")
	}
	wantReceiverCalls := map[string]int{
		"portableRuntimeInventory":           1,
		"portableRuntimeConfiguredProviders": 1,
	}
	gotReceiverCalls := make(map[string]int)
	forbidden := map[string]bool{
		"Execute": true, "Continue": true, "ResolveRoute": true, "RecordRouteAttempt": true,
		"HealthCheck": true, "RouteStatus": true, "TailSessionLog": true,
		"ListHarnesses": true, "ListProviders": true, "ListModels": true, "ListPolicies": true,
	}
	ast.Inspect(method.Body, func(node ast.Node) bool {
		selector, ok := node.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if forbidden[selector.Sel.Name] {
			t.Errorf("portable preparation references forbidden activity %s", selector.Sel.Name)
		}
		if receiver, ok := selector.X.(*ast.Ident); ok && receiver.Name == "s" {
			gotReceiverCalls[selector.Sel.Name]++
		}
		return true
	})
	if fmt.Sprint(gotReceiverCalls) != fmt.Sprint(wantReceiverCalls) {
		t.Fatalf("service receiver calls = %v, want %v", gotReceiverCalls, wantReceiverCalls)
	}
}

func TestPortableRuntimePublicErrorPreservesCombinedClassifications(t *testing.T) {
	err := publicPortableRuntimeError(errors.Join(
		portableruntime.ErrRequestInvalid,
		portableruntime.ErrClosureIncomplete,
		portableruntime.ErrCleanupIncomplete,
	))
	for _, want := range []error{
		ErrPortableRuntimeRequestInvalid,
		ErrPortableRuntimeClosureIncomplete,
		ErrPortableRuntimeCleanupIncomplete,
	} {
		if !errors.Is(err, want) {
			t.Fatalf("combined public error %v does not wrap %v", err, want)
		}
	}
}
