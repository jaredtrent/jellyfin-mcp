package jellyfin

import (
	"fmt"
	"strings"
	"time"
)

// ParseTime parses a date-time as Jellyfin writes it: ISO 8601 in UTC with up
// to seven fractional digits and a Z suffix, such as
// 2024-01-31T18:00:00.1234567Z. A value without an offset is read as UTC.
func ParseTime(s string) (time.Time, bool) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, true
	}
	if t, err := time.Parse(DateTimeFormat, s); err == nil {
		return t, true
	}
	return time.Time{}, false
}

// LocalDateTime formats a Jellyfin instant in the server's time zone, the one
// the server instructions state, as an RFC 3339 timestamp with its offset,
// such as 2024-01-31T00:05:00-05:00. The result is also a valid date input to
// the tools. A value that does not parse is cut to its date and time.
func LocalDateTime(s string) string {
	t, ok := parseInstant(s)
	if !ok {
		return Truncate(s, DateTimeLen)
	}
	return t.In(time.Local).Format(time.RFC3339)
}

// LocalDateTimePtr formats a valid Jellyfin instant in the server's time zone,
// returning nil when s is empty, unparseable, or Jellyfin's 0001-01-01 sentinel.
func LocalDateTimePtr(s string) *string {
	t, ok := parseInstant(strings.TrimSpace(s))
	if !ok {
		return nil
	}
	formatted := t.In(time.Local).Format(time.RFC3339)
	return &formatted
}

// LocalDate formats a Jellyfin instant as its calendar date in the server's
// time zone, truncating unparseable values to DateOnlyLen. Midnight-UTC
// calendar fields such as PremiereDate and EndDate are not instants and must
// not pass through LocalDate.
func LocalDate(s string) string {
	t, ok := parseInstant(s)
	if !ok {
		return Truncate(s, DateOnlyLen)
	}
	return t.In(time.Local).Format(DateOnlyFormat)
}

// NewerFirst reports whether timestamp a is later than b, for sorting
// timestamps newest first. They are compared as instants, because the local
// times LocalDateTime writes change their offset with daylight saving time
// and then no longer sort as strings. A value that does not parse sorts after
// every value that does.
func NewerFirst(a, b string) bool {
	ta, okA := ParseTime(a)
	tb, okB := ParseTime(b)
	if okA != okB {
		return okA
	}
	if !okA {
		return a > b
	}
	return ta.After(tb)
}

// parseInstant is ParseTime for values to convert to local time. Jellyfin
// writes an unset date as 0001-01-01T00:00:00Z, which is left as written
// rather than moved to a time before year 1.
func parseInstant(s string) (time.Time, bool) {
	t, ok := ParseTime(s)
	if !ok || t.Year() <= 1 {
		return time.Time{}, false
	}
	return t, true
}

// LocalizeInstants converts the named instant keys anywhere in v to the
// server's time zone with LocalDateTime, stripping any trailing "Utc" key
// suffix and leaving unnamed date fields untouched.
func LocalizeInstants(v any, keys ...string) any {
	named := make(map[string]bool, len(keys))
	for _, k := range keys {
		named[k] = true
	}
	localizeInstants(v, named)
	return v
}

func localizeInstants(v any, named map[string]bool) {
	switch v := v.(type) {
	case map[string]any:
		converted := map[string]string{}
		for k, val := range v {
			if s, ok := val.(string); ok && named[k] {
				if _, ok := parseInstant(s); ok {
					converted[k] = LocalDateTime(s)
				}
				continue
			}
			localizeInstants(val, named)
		}
		for k, local := range converted {
			delete(v, k)
			v[strings.TrimSuffix(k, "Utc")] = local
		}
	case []any:
		for _, e := range v {
			localizeInstants(e, named)
		}
	case []map[string]any:
		for _, e := range v {
			localizeInstants(e, named)
		}
	}
}

// FormatTrackTicks formats non-negative 100-ns ticks as m:ss, or h:mm:ss from
// one hour up, rounded to the nearest second.
func FormatTrackTicks(ticks int64) string {
	if ticks <= 0 {
		return "0:00"
	}
	sec := (ticks + TicksPerSecond/2) / TicksPerSecond
	if sec >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", sec/3600, sec/60%60, sec%60)
	}
	return fmt.Sprintf("%d:%02d", sec/60, sec%60)
}

// FormatClockTicks formats non-negative 100-ns ticks as h:mm:ss.
func FormatClockTicks(ticks int64) string {
	if ticks <= 0 {
		return "0:00:00"
	}
	sec := ticks / TicksPerSecond
	return fmt.Sprintf("%d:%02d:%02d", sec/3600, sec/60%60, sec%60)
}

// FormatClockTicksPadded formats non-negative 100-ns ticks as zero-padded hh:mm:ss.
func FormatClockTicksPadded(ticks int64) string {
	if ticks <= 0 {
		return "00:00:00"
	}
	sec := ticks / TicksPerSecond
	return fmt.Sprintf("%02d:%02d:%02d", sec/3600, (sec%3600)/60, sec%60)
}
