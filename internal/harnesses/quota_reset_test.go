package harnesses

import "testing"

func TestParseAbsoluteResetUnix(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  int64
	}{
		{name: "empty", input: "", want: 0},
		{name: "rfc3339 utc", input: "2026-05-14T22:00:00Z", want: 1778796000},
		{name: "rfc3339 lowercase", input: "2026-05-14t22:00:00z", want: 1778796000},
		{name: "rfc3339 offset with suffix", input: "2026-05-14T18:00:00-04:00 (America/New_York)", want: 1778796000},
		{name: "rfc3339 fractional", input: "at 2026-05-14T22:00:00.500Z", want: 1778796000},
		{name: "unix seconds bare", input: "1778796000", want: 1778796000},
		{name: "unix seconds prefixed", input: "unix:1778796000 (in 2h)", want: 1778796000},
		{name: "relative time of day", input: "4pm (America/New_York)", want: 0},
		{name: "relative month day", input: "Apr 19, 11am (America/New_York)", want: 0},
		{name: "relative gemini phrase", input: "9:13 PM (23h 46m)", want: 0},
		{name: "relative grok phrase", input: "July 27, 09:48", want: 0},
		{name: "relative codex phrase", input: "04:25 on 28 Aug", want: 0},
		{name: "relative duration", input: "in 5 minutes", want: 0},
		{name: "date without timezone", input: "2026-05-14T22:00:00", want: 0},
		{name: "date only", input: "2026-05-14", want: 0},
		{name: "invalid rfc3339 date", input: "2026-13-45T22:00:00Z", want: 0},
		{name: "negative unix", input: "-1778796000", want: 0},
		{name: "too many digits", input: "1778796000123", want: 0},
		{name: "short number", input: "300", want: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ParseAbsoluteResetUnix(tc.input); got != tc.want {
				t.Errorf("ParseAbsoluteResetUnix(%q) = %d, want %d", tc.input, got, tc.want)
			}
		})
	}
}
