package harnesses

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	// absoluteRFC3339ResetPattern matches an RFC3339 (or RFC3339Nano)
	// timestamp bounded by non-alphanumeric characters or string edges.
	absoluteRFC3339ResetPattern = regexp.MustCompile(`(?i)(?:^|[^0-9A-Za-z])(\d{4}-\d{2}-\d{2}[Tt]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:[Zz]|[+-]\d{2}:\d{2}))(?:$|[^0-9A-Za-z])`)

	// absoluteUnixResetPattern matches a standalone 10-digit Unix epoch
	// timestamp in seconds (2001-09-09 through 2286-11-20).
	absoluteUnixResetPattern = regexp.MustCompile(`(?:^|[\s(:=@\[])(\d{10})(?:$|[\s),.;\]])`)
)

// ParseAbsoluteResetUnix extracts a Unix timestamp in seconds when text
// already contains an unambiguous absolute reset timestamp (RFC3339 or
// 10-digit Unix seconds). It returns 0 for empty strings or relative/yearless
// phrases such as "4pm (America/New_York)", "9:13 PM (23h 46m)", or
// "July 27, 09:48".
func ParseAbsoluteResetUnix(text string) int64 {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return 0
	}
	if match := absoluteRFC3339ResetPattern.FindStringSubmatch(trimmed); match != nil {
		token := strings.ReplaceAll(match[1], "t", "T")
		token = strings.ReplaceAll(token, "z", "Z")
		if ts, err := time.Parse(time.RFC3339Nano, token); err == nil && ts.Unix() > 0 {
			return ts.Unix()
		}
	}
	if match := absoluteUnixResetPattern.FindStringSubmatch(trimmed); match != nil {
		if ts, err := strconv.ParseInt(match[1], 10, 64); err == nil && ts > 0 {
			return ts
		}
	}
	return 0
}
