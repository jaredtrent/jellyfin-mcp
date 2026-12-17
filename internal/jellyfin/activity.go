package jellyfin

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
)

// ActivityQuery selects activity log entries. Its filters mean the same on
// every supported Jellyfin version. Jellyfin 12 applies all but UserID itself;
// on Jellyfin 10.11, whose endpoint takes only a minimum date and whether an
// entry has a user, or when the version is unknown, QueryActivity applies them
// to the most recent entries. The user filter is always applied here.
type ActivityQuery struct {
	MinDate, MaxDate time.Time // inclusive bounds; zero means unbounded
	Type             string    // entries whose type contains this, ignoring case
	Contains         string    // entries whose Name, Overview, or ShortOverview contains this, ignoring case
	ItemID           string    // entries about this item
	UserID           string    // entries about this user, in any ID form
	Username         string    // optional username pushed to Jellyfin 12+ server-side filter
	HasUserID        *bool     // nil = any, true = user events only, false = system events without UserId
	Severities       []string  // entries of any of these levels, from ActivitySeverities; empty means all
	SortBy           string    // one of ActivitySortFields; empty sorts by date
	Ascending        bool      // sort order; the default is descending
	StartIndex       int       // 0-based paging offset into matching entries
	Limit            int       // the most entries to return; must be positive
	// Lookback is the most entries to examine when filters are applied here;
	// zero means ActivityLogLookback.
	Lookback int
}

// ActivitySeverities are the levels an activity log entry can have, in
// Jellyfin's LogLevel order: Trace to Critical, then None.
var ActivitySeverities = []string{"Trace", "Debug", "Information", "Warning", "Error", "Critical", "None"}

// ActivitySortFields are the fields activity log entries can be sorted by, as
// Jellyfin names them.
var ActivitySortFields = []string{"DateCreated", "Name", "Type", "LogSeverity"}

// ActivityResult is what QueryActivity found.
type ActivityResult struct {
	Entries []map[string]any // raw entries in the requested order
	// Total is the total number of matching entries reported by Jellyfin (or
	// matched within the local scan window when Capped is false).
	Total int
	// TotalIsLowerBound is true when local filtering hit Capped before scanning
	// the entire log, making Total a lower bound.
	TotalIsLowerBound bool
	// Capped reports that filters were applied here to only the most recent
	// entries, the query's Lookback, so older matches may be missing.
	Capped bool
}

// QueryActivity returns the activity log entries q selects. The user filter
// is applied here on every version, because no version filters by user ID.
// Whenever a filter or the sort is applied here, the entries examined are the
// most recent ones, newest first, so the window means the same on every
// version.
func QueryActivity(ctx context.Context, client Client, q ActivityQuery) (ActivityResult, error) {
	v, err := client.ServerVersion(ctx)
	serverFilters := err == nil && v.AtLeast(12, 0)
	sortBy := cmp.Or(q.SortBy, "DateCreated")
	newestFirst := sortBy == "DateCreated" && !q.Ascending
	startIdx := max(0, q.StartIndex)
	local := q.UserID != "" || q.Contains != "" || (!serverFilters && (!q.MaxDate.IsZero() || q.Type != "" || q.ItemID != "" || len(q.Severities) > 0 || !newestFirst)) || len(q.Severities) > 1

	params := url.Values{}
	if !q.MinDate.IsZero() {
		params.Set("MinDate", activityTime(q.MinDate))
	}
	if q.HasUserID != nil {
		if *q.HasUserID {
			params.Set("HasUserId", "true")
		} else {
			params.Set("HasUserId", "false")
		}
	} else if q.UserID != "" {
		// Leaves out entries without a user, such as tasks and plugin
		// updates, so the window examined holds more of the user's entries.
		params.Set("HasUserId", "true")
	}
	if serverFilters {
		if !q.MaxDate.IsZero() {
			params.Set("MaxDate", activityTime(q.MaxDate))
		}
		if q.Type != "" {
			params.Set("Type", q.Type)
		}
		if q.ItemID != "" {
			params.Set("ItemId", q.ItemID)
		}
		if q.Username != "" {
			params.Set("Username", q.Username)
		}
		if len(q.Severities) == 1 {
			// The endpoint takes one level; several are applied here.
			params.Set("Severity", q.Severities[0])
		}
		if !local && !newestFirst {
			// Each sort field is sent with its own order: Jellyfin fails a
			// request with more orders than fields. Ties go newest first.
			params.Add("SortBy", sortBy)
			params.Add("SortOrder", sortOrder(q.Ascending))
			if sortBy != "DateCreated" {
				params.Add("SortBy", "DateCreated")
				params.Add("SortOrder", "Descending")
			}
		}
	}

	if !local {
		raw, total, err := fetchActivityRange(ctx, client, params, startIdx, q.Limit)
		if err != nil {
			return ActivityResult{}, err
		}
		return ActivityResult{Entries: raw, Total: total}, nil
	}

	// The entries arrive newest first. In that order the scan can stop once
	// it has enough matches for the requested slice; any other order needs the
	// whole window.
	need := startIdx + q.Limit
	lookback := max(cmp.Or(q.Lookback, ActivityLogLookback), need)
	var matched []map[string]any
	stoppedEarly := false
	stop := func(m map[string]any) bool {
		if newestFirst && len(matched) >= need {
			stoppedEarly = true
			return true
		}
		if q.matches(m) {
			matched = append(matched, m)
		}
		return false
	}
	raw, serverTotal, err := FetchAllPagesUntil(ctx, client, "/System/ActivityLog/Entries", params, lookback, stop)
	if err != nil {
		return ActivityResult{}, err
	}
	if !newestFirst {
		q.sort(matched)
	}
	complete := newestFirst && len(matched) >= need
	capped := !complete && len(raw) >= lookback && serverTotal > len(raw)
	var page []map[string]any
	if startIdx < len(matched) {
		end := min(len(matched), need)
		page = matched[startIdx:end]
	} else {
		page = []map[string]any{}
	}
	return ActivityResult{
		Entries:           page,
		Total:             len(matched),
		TotalIsLowerBound: capped || (stoppedEarly && serverTotal > len(raw)),
		Capped:            capped,
	}, nil
}

func fetchActivityRange(ctx context.Context, client Client, baseParams url.Values, startIdx, limit int) ([]map[string]any, int, error) {
	if limit <= 0 {
		limit = DefaultMaxItems
	}
	params := make(url.Values, len(baseParams)+2)
	for k, v := range baseParams {
		params[k] = slices.Clone(v)
	}
	var out []map[string]any
	curStart := max(0, startIdx)
	totalRecords := 0
	for len(out) < limit {
		fetchSize := min(DefaultPageSize, limit-len(out))
		params.Set("Limit", fmt.Sprintf("%d", fetchSize))
		params.Set("StartIndex", fmt.Sprintf("%d", curStart))
		var result map[string]any
		if err := client.Get(ctx, "/System/ActivityLog/Entries", params, &result); err != nil {
			return nil, 0, err
		}
		rawItems := ToSlice(result["Items"])
		totalRecords = GetInt(result, "TotalRecordCount")
		if len(rawItems) == 0 {
			break
		}
		for _, r := range rawItems {
			if m := ToMap(r); m != nil {
				out = append(out, m)
			}
		}
		curStart += len(rawItems)
		if curStart >= totalRecords {
			break
		}
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, totalRecords, nil
}

// matches applies q's filters to an entry with Jellyfin 12's meaning.
func (q ActivityQuery) matches(m map[string]any) bool {
	if q.HasUserID != nil {
		hasUID := strings.TrimSpace(GetString(m, "UserId")) != ""
		if *q.HasUserID != hasUID {
			return false
		}
	}
	if q.UserID != "" && NormalizeID(GetString(m, "UserId")) != NormalizeID(q.UserID) {
		return false
	}
	if q.ItemID != "" && NormalizeID(GetString(m, "ItemId")) != NormalizeID(q.ItemID) {
		return false
	}
	if q.Type != "" && !strings.Contains(strings.ToLower(GetString(m, "Type")), strings.ToLower(q.Type)) {
		return false
	}
	if q.Contains != "" {
		needle := strings.ToLower(q.Contains)
		hay := strings.ToLower(GetString(m, "Name") + "\n" + GetString(m, "Overview") + "\n" + GetString(m, "ShortOverview"))
		if !strings.Contains(hay, needle) {
			return false
		}
	}
	if len(q.Severities) > 0 && !slices.Contains(q.Severities, GetString(m, "Severity")) {
		return false
	}
	if !q.MinDate.IsZero() {
		if t, ok := ParseTime(GetString(m, "Date")); !ok || t.Before(q.MinDate) {
			return false
		}
	}
	if !q.MaxDate.IsZero() {
		if t, ok := ParseTime(GetString(m, "Date")); !ok || t.After(q.MaxDate) {
			return false
		}
	}
	return true
}

// sort orders entries as Jellyfin 12 does: by q's field, then newest first.
func (q ActivityQuery) sort(entries []map[string]any) {
	date := func(m map[string]any) time.Time {
		t, _ := ParseTime(GetString(m, "Date"))
		return t
	}
	key := func(a, b map[string]any) int {
		switch q.SortBy {
		case "Name", "Type":
			return strings.Compare(GetString(a, q.SortBy), GetString(b, q.SortBy))
		case "LogSeverity":
			return cmp.Compare(slices.Index(ActivitySeverities, GetString(a, "Severity")), slices.Index(ActivitySeverities, GetString(b, "Severity")))
		}
		return date(a).Compare(date(b))
	}
	slices.SortStableFunc(entries, func(a, b map[string]any) int {
		c := key(a, b)
		if !q.Ascending {
			c = -c
		}
		if c == 0 {
			c = date(b).Compare(date(a))
		}
		return c
	})
}

// activityTime formats a bound with the seven fractional digits .NET reads,
// so a bound such as the last nanosecond of a day is not rounded to a whole
// second that leaves out that second's entries.
func activityTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.0000000Z07:00")
}

func sortOrder(ascending bool) string {
	if ascending {
		return "Ascending"
	}
	return "Descending"
}

// PlaybackActivityEvent holds the latest activity-log PlaybackStopped metadata
// recorded for an item.
type PlaybackActivityEvent struct {
	PlayedAt      string
	EntryName     string
	ShortOverview string
}

// PlaybackActivityByItem returns the latest VideoPlaybackStopped or
// AudioPlaybackStopped event per normalized item ID for userID, plus whether
// the scan stopped at ActivityLogLookback before examining older entries.
// When username is non-empty on Jellyfin 12+, the server filters by Username
// before paging so the lookback covers that user's events rather than the
// whole household's.
func PlaybackActivityByItem(ctx context.Context, client Client, userID, username string) (map[string]PlaybackActivityEvent, bool, error) {
	return PlaybackActivityByItemWindow(ctx, client, userID, username, "", time.Time{}, time.Time{})
}

// PlaybackActivityByItemWindow is PlaybackActivityByItem with optional itemID
// and [minDate, maxDate] activity-log bounds.
func PlaybackActivityByItemWindow(ctx context.Context, client Client, userID, username, itemID string, minDate, maxDate time.Time) (map[string]PlaybackActivityEvent, bool, error) {
	result, err := QueryActivity(ctx, client, ActivityQuery{
		Type:     "PlaybackStopped",
		UserID:   userID,
		Username: strings.TrimSpace(username),
		ItemID:   strings.TrimSpace(itemID),
		MinDate:  minDate,
		MaxDate:  maxDate,
		Limit:    ActivityLogLookback,
	})
	if err != nil {
		return nil, false, fmt.Errorf("reading playback from the activity log: %w", err)
	}
	events := make(map[string]PlaybackActivityEvent, len(result.Entries))
	for _, m := range result.Entries {
		id := GetString(m, "ItemId")
		if id == "" {
			continue
		}
		norm := NormalizeID(id)
		if _, exists := events[norm]; !exists {
			events[norm] = PlaybackActivityEvent{
				PlayedAt:      GetString(m, "Date"),
				EntryName:     GetString(m, "Name"),
				ShortOverview: GetString(m, "ShortOverview"),
			}
		}
	}
	return events, result.Capped, nil
}

// PlaybackActivityUsersForItem returns the set of normalized user IDs that have
// at least one VideoPlaybackStopped or AudioPlaybackStopped entry for itemID
// within ActivityLogLookback.
func PlaybackActivityUsersForItem(ctx context.Context, client Client, itemID string) (map[string]bool, bool, error) {
	result, err := QueryActivity(ctx, client, ActivityQuery{
		Type:   "PlaybackStopped",
		ItemID: strings.TrimSpace(itemID),
		Limit:  ActivityLogLookback,
	})
	if err != nil {
		return nil, false, err
	}
	byUser := make(map[string]bool, len(result.Entries))
	for _, m := range result.Entries {
		if uid := NormalizeID(GetString(m, "UserId")); uid != "" {
			byUser[uid] = true
		}
	}
	return byUser, result.Capped, nil
}

// PlayedItemIDs returns the normalized IDs of the items userID has played,
// as the activity log records it: a VideoPlaybackStopped or
// AudioPlaybackStopped entry, looking back at most ActivityLogLookback
// entries. Marking an item played by hand writes no such entry.
func PlayedItemIDs(ctx context.Context, client Client, userID string) (map[string]bool, error) {
	played, _, err := PlayedItemIDsWithCap(ctx, client, userID)
	return played, err
}

// PlayedItemIDsWithCap is PlayedItemIDs plus a boolean reporting whether the
// activity-log scan stopped at ActivityLogLookback before examining all older
// entries.
func PlayedItemIDsWithCap(ctx context.Context, client Client, userID string) (map[string]bool, bool, error) {
	events, capped, err := PlaybackActivityByItem(ctx, client, userID, "")
	if err != nil {
		return nil, false, err
	}
	played := make(map[string]bool, len(events))
	for norm := range events {
		played[norm] = true
	}
	return played, capped, nil
}
