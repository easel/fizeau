package modelmatch

import (
	"fmt"
	"strings"

	"github.com/easel/fizeau/internal/modelcatalog"
)

// NormalizeModelID resolves a caller-supplied model name against the server's
// canonical model catalog (the IDs returned by GET /v1/models).
//
// Matching outcomes:
//   - 0 matches → returns the original requested string, no error
//   - 1 match   → returns the catalog entry, no error
//   - 2+ matches → returns "" and an ambiguity error listing the candidates
//
// A Fast sibling is not a match unless the request names that exact model.
// When every remaining candidate is Fast, the original request is returned.
func NormalizeModelID(requested string, catalog []string) (string, error) {
	if strings.TrimSpace(requested) == "" {
		return requested, nil
	}
	id, _, ambiguous := ClassifyMatch(requested, catalog, nil)
	if len(ambiguous) > 0 {
		return "", fmt.Errorf("ambiguous model %q: matches %v", requested, ambiguous)
	}
	if id == "" {
		return requested, nil
	}
	return id, nil
}

// ClassifyMatch resolves requested against pool.
//
// Exact identity keeps punctuation and ignores one vendor prefix when the
// request itself has none. A unique exact identity is returned with exact
// set only when no other non-fast candidate remains, so a longer sibling
// such as gpt-5.6-terra-pro stays ambiguous with gpt-5.6-terra. Non-exact
// matches drop Fast candidates. A nil isFast uses the name-token check.
//
// Returns one of:
//   - id set and ambiguous nil: one remaining candidate
//   - id empty and ambiguous set: two or more remaining candidates, pool order
//   - all empty: no eligible candidate
func ClassifyMatch(requested string, pool []string, isFast func(string) bool) (id string, exact bool, ambiguous []string) {
	if strings.TrimSpace(requested) == "" {
		return "", false, nil
	}
	if isFast == nil {
		isFast = modelcatalog.IsFastModel
	}
	matches := Match(requested, pool)
	kept := make([]string, 0, len(matches))
	exactCount := 0
	for _, candidate := range matches {
		identity := exactModelIdentity(requested, candidate)
		if !identity && isFast(candidate) {
			continue
		}
		kept = append(kept, candidate)
		if identity {
			exactCount++
		}
	}
	switch len(kept) {
	case 0:
		return "", false, nil
	case 1:
		return kept[0], exactCount == 1, nil
	default:
		return "", false, kept
	}
}

// exactModelIdentity reports whether candidate is the same model as requested.
// A request that contains a slash must match the full string. A request without
// a slash matches the vendor-stripped candidate. Comparison is case-insensitive
// and keeps punctuation, so grok-4.5 does not identify grok-4.5-fast.
func exactModelIdentity(requested, candidate string) bool {
	reqKey := strings.ToLower(strings.TrimSpace(requested))
	resKey := strings.ToLower(strings.TrimSpace(candidate))
	if reqKey == "" || resKey == "" {
		return false
	}
	if strings.Contains(reqKey, "/") {
		return reqKey == resKey
	}
	if slash := strings.Index(resKey, "/"); slash > 0 {
		resKey = resKey[slash+1:]
	}
	return reqKey == resKey
}
