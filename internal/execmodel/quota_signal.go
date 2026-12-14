package execmodel

import "time"

// QuotaSignal is the structured shape returned by every per-provider parser.
// All fields are zero values when the corresponding header is missing.
//
// The router treats a QuotaSignal as actionable only when Present is true; that
// guards against treating a response with no rate-limit headers (e.g. a
// 200 from a self-hosted endpoint) as "remaining tokens = 0".
type QuotaSignal struct {
	// Present is true when the response carried at least one recognized
	// rate-limit header. Consumers must check Present before reading the
	// numeric fields.
	Present bool

	// RemainingTokens is the remaining token budget in the current window.
	// -1 means the provider did not report a token budget on this response.
	RemainingTokens int64
	// RemainingRequests is the remaining request budget in the current
	// window. -1 means the provider did not report a request budget.
	RemainingRequests int64

	// ResetTime is the absolute wall-clock instant when the smaller of the
	// remaining-tokens / remaining-requests window resets. Zero when no
	// reset header was supplied.
	ResetTime time.Time

	// RetryAfter is the duration carried by an explicit Retry-After header.
	// Zero when absent. RetryAfter > 0 always indicates the provider has
	// already returned a 429-class response and wants the caller to wait.
	RetryAfter time.Duration
}

// retryAfterTime returns the wall-clock instant the provider wants the caller
// to retry after, or zero when neither RetryAfter nor ResetTime are set.
// RetryAfter takes precedence because it is always provider-authoritative;
// ResetTime is the fall-back when only the reset window is exposed.
func (s QuotaSignal) retryAfterTime(now time.Time) time.Time {
	if s.RetryAfter > 0 {
		return now.Add(s.RetryAfter)
	}
	return s.ResetTime
}

// IsExhausted applies the conservative "remaining tokens/requests would not
// last to the next reset" heuristic from the bead. The current rule:
//
//   - explicit Retry-After > 0 (provider already returned 429) — exhausted
//   - RemainingRequests reported and == 0 — exhausted
//   - RemainingTokens reported and == 0 — exhausted
//
// Returns the wall-clock retry-after time (zero when nothing actionable was
// signaled). The "will-exhaust-before-reset" predicate is intentionally
// conservative: only zero-budget triggers exhaustion. That keeps false
// positives out of the dispatch path while still catching the cases where
// the provider has authoritatively said "no more headroom in this window."
func (s QuotaSignal) IsExhausted(now time.Time) (bool, time.Time) {
	if !s.Present {
		return false, time.Time{}
	}
	if s.RetryAfter > 0 {
		return true, s.retryAfterTime(now)
	}
	if s.RemainingRequests == 0 || s.RemainingTokens == 0 {
		// "0" only counts when the header was actually present. The
		// parsers use -1 for "not reported" so a missing header does
		// not look like exhaustion.
		return true, s.retryAfterTime(now)
	}
	return false, time.Time{}
}
