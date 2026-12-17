package jellyfin

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// LatestItemsLimit is how many items the latest-items views show.
const LatestItemsLimit = 20

// LatestOptions carries optional /Items/Latest query filters.
type LatestOptions struct {
	ParentID         string
	IncludeItemTypes string
	IsPlayed         *bool
	GroupItems       *bool
}

// FetchLatest returns the most recently added items, newest first, as compact
// item summaries for the configured user. parentID, when set, limits them to one library.
//
// /Items/Latest is user-scoped: without a user the server answers 404, and an
// API key carries no user, so the resolved user is always sent.
func FetchLatest(ctx context.Context, client Client, parentID string, limit int) ([]MediaItem, error) {
	userID, err := client.GetUserID(ctx)
	if err != nil {
		return nil, err
	}
	return FetchLatestForUser(ctx, client, userID, parentID, limit)
}

// FetchLatestForUser returns the most recently added items visible to userID,
// newest first, as compact item summaries. parentID, when set, limits them to one library.
func FetchLatestForUser(ctx context.Context, client Client, userID, parentID string, limit int) ([]MediaItem, error) {
	return FetchLatestWithOptions(ctx, client, userID, LatestOptions{ParentID: parentID}, limit)
}

// FetchLatestWithOptions returns the most recently added items visible to userID
// with optional type, played, and grouping filters, including date_added.
func FetchLatestWithOptions(ctx context.Context, client Client, userID string, opts LatestOptions, limit int) ([]MediaItem, error) {
	params := url.Values{
		"UserId": {userID},
		"Limit":  {fmt.Sprintf("%d", limit)},
		"Fields": {"Overview,DateCreated"},
	}
	if opts.ParentID != "" {
		params.Set("ParentId", opts.ParentID)
	}
	if t := strings.TrimSpace(opts.IncludeItemTypes); t != "" {
		params.Set("IncludeItemTypes", t)
	}
	if opts.IsPlayed != nil {
		params.Set("IsPlayed", strconv.FormatBool(*opts.IsPlayed))
	}
	if opts.GroupItems != nil {
		params.Set("GroupItems", strconv.FormatBool(*opts.GroupItems))
	}
	var result []map[string]any
	if err := client.Get(ctx, "/Items/Latest", params, &result); err != nil {
		return nil, err
	}
	items := make([]MediaItem, 0, len(result))
	for _, raw := range result {
		if raw != nil {
			mi := MediaItemFrom(raw)
			if dc := GetString(raw, "DateCreated"); dc != "" {
				mi.DateAdded = LocalDate(dc)
			}
			items = append(items, mi)
		}
	}
	return items, nil
}
