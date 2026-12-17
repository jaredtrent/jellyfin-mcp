package tools

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

func registerDevicesTool(server *mcp.Server, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool) {
	isCallerToken := client.IsCallerToken
	ok, ro, annot := toolMode(enabled, "jellyfin_devices", AnnotDestructive, AnnotReadOnly)
	if !ok {
		return
	}
	devActions := MultiActionCatalogs["jellyfin_devices"]
	attachDeviceBounds := func(s *jsonschema.Schema) {
		jf.WithPropBounds(s, "limit", jf.Ptr(1.0), jf.Ptr(float64(jf.MaxLimitCap)))
		jf.WithPropBounds(s, "days", jf.Ptr(0.0), nil)
		jf.WithPropBounds(s, "inactive_days", jf.Ptr(1.0), nil)
	}
	schema := jf.WithEnums[jf.DevicesInput](map[string][]any{
		"action": devActions.AllEnum(),
	})
	attachDeviceBounds(schema)
	desc := "List, inspect, rename, or sign out registered devices, and list, create, or revoke administrator API keys. Device limits: blocking a device is unsupported in Jellyfin (not due to --disable-destructive); delete only signs a device out so it must sign in again (to restrict a user to specific devices, use jellyfin_users update_policy with policy={'EnableAllDevices':false,'EnabledDevices':[...]}; Jellyfin has no scheduled automatic device cleanup). --disable-destructive refuses delete, rename, create_api_key, and revoke_api_key: state the refusal up front without listing devices first, never offer refused actions, point manual device removal or renaming to Dashboard -> Devices, and point API key creation or revocation to Dashboard -> Administration -> API Keys. Call delete, rename, create_api_key, or revoke_api_key with confirm unset first to preview (delete accepts device_id or batch device_ids and previews app, last_user, last_activity, and live session state). API key limits: every Jellyfin API key grants full administrator access (no read-only or scoped keys), keys never expire, and keys cannot be renamed in place (create a new key and revoke the old one to rotate)."
	if ro {
		schema = jf.WithEnumsFiltered[jf.DevicesInput](map[string][]any{"action": devActions.ReadOnlyEnum()}, []string{"action", "device_id", "user_id", "name", "limit", "days", "inactive_days"})
		attachDeviceBounds(schema)
		desc = "List registered devices (with last-activity window, staleness, user, or name filters), inspect one device's details, or list administrator API keys with masked tokens and last-activity dates. Blocking a device is unsupported in Jellyfin; every Jellyfin API key grants full administrator access and never expires. Device renaming/deletion and API key creation/revocation require the admin-server toolset."
	}
	mcp.AddTool(server, &mcp.Tool{
		Name:        "jellyfin_devices",
		Title:       "Devices & API Keys",
		InputSchema: schema,
		Description: desc,
		Annotations: annot,
	}, func(ctx context.Context, req *mcp.CallToolRequest, args jf.DevicesInput) (*mcp.CallToolResult, any, error) {
		if ro {
			if res := devActions.RequireReadOnly(args.Action); res != nil {
				return res, nil, nil
			}
		}
		switch args.Action {
		case "rename", "delete", "create_api_key", "revoke_api_key":
			if res := jf.DestructiveDisabledError(ctx); res != nil {
				return res, nil, nil
			}
		}
		if res := sanitizeAndCheckDeviceParams(&args); res != nil {
			return res, nil, nil
		}
		switch args.Action {
		case "list":
			return handleDevicesList(ctx, client, enabled, args), nil, nil
		case "get":
			return handleDeviceGet(ctx, client, args), nil, nil
		case "rename":
			return handleDeviceRename(ctx, req, client, args), nil, nil
		case "delete":
			return handleDeviceDelete(ctx, req, client, args), nil, nil
		case "api_keys":
			return handleListAPIKeys(ctx, client, isCallerToken), nil, nil
		case "create_api_key":
			return handleCreateAPIKey(ctx, req, client, args), nil, nil
		case "revoke_api_key":
			return handleRevokeAPIKey(ctx, req, client, args, isCallerToken), nil, nil
		default:
			return devActions.InvalidActionErr(args.Action), nil, nil
		}
	})
}

func handleDeviceGet(ctx context.Context, client jf.Client, args jf.DevicesInput) *mcp.CallToolResult {
	if args.DeviceID == "" {
		return jf.ErrResult("device_id is required. Use 'list' to find device IDs.")
	}
	device, errRes := fetchDeviceInfo(ctx, client, args.DeviceID)
	if errRes != nil {
		return errRes
	}
	return jf.TextResult(jf.FormatJSON(deviceDetail(device)))
}

func handleListAPIKeys(ctx context.Context, client jf.Client, isCallerToken func(string) bool) *mcp.CallToolResult {
	var result map[string]any
	if err := client.Get(ctx, "/Auth/Keys", nil, &result); err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err)
	}
	rawItems := jf.ToSlice(result["Items"])
	items := make([]map[string]any, 0, len(rawItems))
	for _, raw := range rawItems {
		items = append(items, projectAPIKeyRow(jf.ToMap(raw), isCallerToken))
	}
	return jf.TextResult(fmt.Sprintf("API keys (%d; every key grants full administrator access with no user/device scope and never expires; tokens masked to last 4 characters; last_activity is null when never used):\n\n%s", len(items), jf.FormatJSON(items)))
}

func sanitizeAndCheckDeviceParams(args *jf.DevicesInput) *mcp.CallToolResult {
	args.DeviceID = strings.TrimSpace(args.DeviceID)
	args.DeviceIDs = jf.SplitIDs(args.DeviceIDs)
	args.NewName = strings.TrimSpace(args.NewName)
	args.UserID = strings.TrimSpace(args.UserID)
	args.Name = strings.TrimSpace(args.Name)
	args.Key = strings.TrimSpace(args.Key)
	args.AppName = strings.TrimSpace(args.AppName)
	args.DateCreated = strings.TrimSpace(args.DateCreated)

	hasDev := args.DeviceID != "" || len(args.DeviceIDs) > 0
	hasKey := args.Key != "" || args.AppName != "" || args.DateCreated != ""
	hasListFilters := args.UserID != "" || args.Name != "" || args.Limit != 0 || args.Days != nil || args.InactiveDays != nil

	var stray []string
	switch args.Action {
	case "list":
		if hasDev {
			stray = append(stray, "device_id/device_ids (use action='get' for one device)")
		}
		if args.NewName != "" {
			stray = append(stray, "new_name")
		}
		if hasKey {
			stray = append(stray, "app_name/key/date_created")
		}
		if args.Confirm != nil {
			stray = append(stray, "confirm")
		}
	case "get":
		if len(args.DeviceIDs) > 0 {
			stray = append(stray, "device_ids (pass single device_id)")
		}
		if args.NewName != "" {
			stray = append(stray, "new_name (use action='rename')")
		}
		if hasKey {
			stray = append(stray, "app_name/key/date_created")
		}
		if hasListFilters {
			stray = append(stray, "user_id/name/limit/days/inactive_days")
		}
		if args.Confirm != nil {
			stray = append(stray, "confirm")
		}
	case "rename":
		if len(args.DeviceIDs) > 0 {
			stray = append(stray, "device_ids (rename takes a single device_id)")
		}
		if hasKey {
			stray = append(stray, "app_name/key/date_created")
		}
		if hasListFilters {
			stray = append(stray, "user_id/name/limit/days/inactive_days")
		}
	case "delete":
		if args.NewName != "" {
			stray = append(stray, "new_name")
		}
		if hasKey {
			stray = append(stray, "app_name/key/date_created")
		}
		if hasListFilters {
			stray = append(stray, "user_id/name/limit/days/inactive_days")
		}
	case "api_keys":
		if hasDev || args.NewName != "" || hasKey || hasListFilters {
			stray = append(stray, "device_id/device_ids/new_name/app_name/key/date_created/user_id/name/limit/days/inactive_days")
		}
		if args.Confirm != nil {
			stray = append(stray, "confirm")
		}
	case "create_api_key":
		if hasDev || args.NewName != "" || hasListFilters {
			stray = append(stray, "device_id/device_ids/new_name/user_id/name/limit/days/inactive_days")
		}
		if args.Key != "" || args.DateCreated != "" {
			stray = append(stray, "key/date_created")
		}
	case "revoke_api_key":
		if hasDev || args.NewName != "" || hasListFilters {
			stray = append(stray, "device_id/device_ids/new_name/user_id/name/limit/days/inactive_days")
		}
	}
	if len(stray) > 0 {
		return jf.ErrResult("Parameter(s) %s do not apply to action '%s'; omit them.", strings.Join(stray, ", "), args.Action)
	}
	return nil
}

type scoredDeviceRow struct {
	row        map[string]any
	seen       time.Time
	hasInstant bool
}

func handleDevicesList(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, args jf.DevicesInput) *mcp.CallToolResult {
	if args.Limit < 0 {
		return jf.ErrResult("limit must be between 1 and %d.", jf.MaxLimitCap)
	}
	if args.Days != nil && *args.Days < 0 {
		return jf.ErrResult("days must be 0 (all registered devices) or a positive number of days; got %d.", *args.Days)
	}
	if args.InactiveDays != nil && *args.InactiveDays <= 0 {
		return jf.ErrResult("inactive_days must be a positive number of days; got %d.", *args.InactiveDays)
	}
	if args.Days != nil && args.InactiveDays != nil {
		return jf.ErrResult("Pass either days (recently active, or 0 for all devices) or inactive_days (stale/undated devices), not both.")
	}

	// Fetch all registered devices without ?userId= because Jellyfin's /Devices?userId=
	// checks the user's EnableAllDevices policy rather than LastUserId, returning every
	// device on the server when EnableAllDevices is true. Filter LastUserId/LastUserName locally.
	var resolvedUserID, resolvedUserName string
	if args.UserID != "" {
		uid, uname, err := jf.ResolveUserWithName(ctx, client, args.UserID)
		if err != nil {
			return resolveUserErrResult(err, enabled)
		}
		resolvedUserID = uid
		resolvedUserName = strings.TrimSpace(uname)
	}

	var result map[string]any
	if err := client.Get(ctx, "/Devices", nil, &result); err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err)
	}
	rawItems := jf.ToSlice(result["Items"])
	totalDevices := len(rawItems)

	now := time.Now()
	staleMode := args.InactiveDays != nil
	allTimeMode := !staleMode && ((args.Days != nil && *args.Days == 0) || (args.Days == nil && resolvedUserID != ""))
	windowDays := 30
	if !staleMode && !allTimeMode && args.Days != nil {
		windowDays = *args.Days
	}

	var cutoff time.Time
	if staleMode {
		cutoff = now.AddDate(0, 0, -*args.InactiveDays)
	} else if !allTimeMode {
		cutoff = now.AddDate(0, 0, -windowDays)
	}

	nameNeedle := strings.ToLower(args.Name)
	normResolvedUID := jf.NormalizeID(resolvedUserID)
	candidates := make([]scoredDeviceRow, 0, len(rawItems))
	olderOrUndatedOmitted := 0
	undatedCount := 0
	for _, raw := range rawItems {
		m := jf.ToMap(raw)
		if len(m) == 0 {
			continue
		}
		if resolvedUserID != "" {
			lastUID := jf.NormalizeID(jf.GetString(m, "LastUserId"))
			lastUName := strings.TrimSpace(jf.GetString(m, "LastUserName"))
			matchID := lastUID != "" && lastUID == normResolvedUID
			matchName := resolvedUserName != "" && strings.EqualFold(lastUName, resolvedUserName)
			if !matchID && !matchName {
				continue
			}
		}
		row, seen, hasInstant := projectDeviceListRow(m)
		if nameNeedle != "" && !matchesDeviceNameFilter(row, nameNeedle) {
			continue
		}
		if !hasInstant {
			undatedCount++
		}
		switch {
		case staleMode:
			if hasInstant && !seen.Before(cutoff) {
				continue
			}
		case allTimeMode:
			// Keep all registered devices, including undated ones.
		default:
			if !hasInstant || seen.Before(cutoff) {
				olderOrUndatedOmitted++
				continue
			}
		}
		candidates = append(candidates, scoredDeviceRow{row: row, seen: seen, hasInstant: hasInstant})
	}

	if staleMode {
		sort.Slice(candidates, func(i, j int) bool {
			if candidates[i].hasInstant != candidates[j].hasInstant {
				return !candidates[i].hasInstant
			}
			if !candidates[i].hasInstant {
				return jf.GetString(candidates[i].row, "id") < jf.GetString(candidates[j].row, "id")
			}
			return candidates[i].seen.Before(candidates[j].seen)
		})
	} else {
		sort.Slice(candidates, func(i, j int) bool {
			if candidates[i].hasInstant != candidates[j].hasInstant {
				return candidates[i].hasInstant
			}
			if !candidates[i].hasInstant {
				return jf.GetString(candidates[i].row, "id") < jf.GetString(candidates[j].row, "id")
			}
			return candidates[i].seen.After(candidates[j].seen)
		})
	}

	matchedCount := len(candidates)
	limit := jf.ClampInt(args.Limit, 50, jf.MaxLimitCap)
	items := make([]map[string]any, 0, min(matchedCount, limit))
	for i := 0; i < matchedCount && i < limit; i++ {
		items = append(items, candidates[i].row)
	}

	var scopeParts []string
	if resolvedUserID != "" {
		label := args.UserID
		if resolvedUserName != "" && !strings.EqualFold(resolvedUserName, args.UserID) {
			label = resolvedUserName
		}
		scopeParts = append(scopeParts, fmt.Sprintf("filtered to last_user '%s' (%s)", label, resolvedUserID))
	}
	if args.Name != "" {
		scopeParts = append(scopeParts, fmt.Sprintf("matching name '%s'", args.Name))
	}
	switch {
	case staleMode:
		scopeParts = append(scopeParts, fmt.Sprintf("%d idle >= %d days or undated out of %d registered, showing %d", matchedCount, *args.InactiveDays, totalDevices, len(items)))
	case allTimeMode:
		scopeParts = append(scopeParts, fmt.Sprintf("all-time view: %d matched (%d undated) out of %d registered, showing %d", matchedCount, undatedCount, totalDevices, len(items)))
	default:
		part := fmt.Sprintf("%d total, %d active in last %d days, showing %d", totalDevices, matchedCount, windowDays, len(items))
		if olderOrUndatedOmitted > 0 {
			if matchedCount == len(items) {
				part += fmt.Sprintf(" (all %d active in-window devices shown; %d older or undated outside %d-day window omitted, not truncated by limit; pass days=0 for all or inactive_days=N for stale devices)", len(items), olderOrUndatedOmitted, windowDays)
			} else {
				part += fmt.Sprintf(" (%d older or undated outside %d-day window omitted; pass days=0 for all or inactive_days=N for stale devices)", olderOrUndatedOmitted, windowDays)
			}
		}
		scopeParts = append(scopeParts, part)
	}
	if matchedCount > len(items) {
		if args.Limit > jf.MaxLimitCap {
			scopeParts = append(scopeParts, fmt.Sprintf("%d more matched beyond max limit=%d", matchedCount-len(items), jf.MaxLimitCap))
		} else {
			scopeParts = append(scopeParts, fmt.Sprintf("%d more matched; raise limit up to %d or filter by user_id/name", matchedCount-len(items), jf.MaxLimitCap))
		}
	} else if args.Limit > jf.MaxLimitCap {
		scopeParts = append(scopeParts, fmt.Sprintf("limit clamped to max %d", jf.MaxLimitCap))
	}
	scopeParts = append(scopeParts, "last_user shows most recent user only")

	return jf.TextResult(fmt.Sprintf("Registered devices (%s):\n\n%s", strings.Join(scopeParts, "; "), jf.FormatJSON(items)))
}

func projectDeviceListRow(m map[string]any) (map[string]any, time.Time, bool) {
	reported := strings.TrimSpace(jf.GetString(m, "Name"))
	custom := strings.TrimSpace(jf.GetString(m, "CustomName"))
	name := reported
	if custom != "" {
		name = custom
	}
	rawLast := strings.TrimSpace(jf.GetString(m, "DateLastActivity"))
	localPtr := jf.LocalDateTimePtr(rawLast)
	var seen time.Time
	hasInstant := false
	if localPtr != nil {
		seen, hasInstant = jf.ParseTime(rawLast)
	}
	row := map[string]any{
		"id":            jf.GetString(m, "Id"),
		"name":          name,
		"app_name":      jf.GetString(m, "AppName"),
		"app_version":   jf.GetString(m, "AppVersion"),
		"last_user":     jf.GetString(m, "LastUserName"),
		"last_activity": localPtr,
	}
	if custom != "" && reported != "" && reported != custom {
		row["reported_name"] = reported
	}
	return row, seen, hasInstant
}

func matchesDeviceNameFilter(row map[string]any, lowerNeedle string) bool {
	tokens := strings.Fields(lowerNeedle)
	if len(tokens) == 0 {
		return true
	}
	haystack := strings.ToLower(strings.Join([]string{
		jf.GetString(row, "name"),
		jf.GetString(row, "reported_name"),
		jf.GetString(row, "app_name"),
		jf.GetString(row, "id"),
	}, " "))
	for _, tok := range tokens {
		if !strings.Contains(haystack, tok) {
			return false
		}
	}
	return true
}

func fetchDeviceInfo(ctx context.Context, client jf.Client, deviceID string) (map[string]any, *mcp.CallToolResult) {
	var device map[string]any
	if err := client.Get(ctx, "/Devices/Info", url.Values{"id": {deviceID}}, &device); err != nil {
		if jf.HasHTTPStatus(err, http.StatusNotFound) {
			return nil, jf.ErrResult("No device has ID '%s'; use jellyfin_devices action='list' to find device IDs.", deviceID)
		}
		return nil, jf.ErrResult("Jellyfin API error: %v", err)
	}
	if len(device) == 0 {
		return nil, jf.ErrResult("No device has ID '%s'; use jellyfin_devices action='list' to find device IDs.", deviceID)
	}
	return device, nil
}

func handleDeviceRename(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.DevicesInput) *mcp.CallToolResult {
	if args.DeviceID == "" {
		return jf.ErrResult("device_id is required for rename. Use 'list' to find device IDs.")
	}
	if args.NewName == "" {
		return jf.ErrResult("new_name is required for rename.")
	}
	device, errRes := fetchDeviceInfo(ctx, client, args.DeviceID)
	if errRes != nil {
		return errRes
	}
	reported := strings.TrimSpace(jf.GetString(device, "Name"))
	custom := strings.TrimSpace(jf.GetString(device, "CustomName"))
	curDisplay := reported
	if custom != "" {
		curDisplay = custom
	}
	if custom == args.NewName || (custom == "" && reported == args.NewName) {
		return jf.TextResult(fmt.Sprintf("Device '%s' (ID '%s') already uses display name '%s'; nothing changed.", curDisplay, args.DeviceID, args.NewName))
	}
	app := strings.TrimSpace(jf.GetString(device, "AppName"))
	lastUser := strings.TrimSpace(jf.GetString(device, "LastUserName"))
	meta := fmt.Sprintf("ID '%s'", args.DeviceID)
	if app != "" {
		meta += fmt.Sprintf(", app '%s'", app)
	}
	if lastUser != "" {
		meta += fmt.Sprintf(", last user '%s'", lastUser)
	}
	warning := fmt.Sprintf("Rename device '%s' (%s) to '%s'? This updates its custom display name on the Jellyfin server.", curDisplay, meta, args.NewName)
	if result := jf.DestructiveGate(ctx, req, args.Confirm, warning); result != nil {
		return result
	}

	params := url.Values{"id": {args.DeviceID}}
	var opts map[string]any
	_ = client.Get(ctx, "/Devices/Options", params, &opts)
	if opts == nil {
		opts = map[string]any{}
	}
	opts["DeviceId"] = args.DeviceID
	opts["CustomName"] = args.NewName
	if err := client.PostNoContent(ctx, "/Devices/Options", params, opts); err != nil {
		return jf.WriteErrResult("Failed to rename device", err, "Check action='get' before retrying.")
	}
	if reported != "" && reported != args.NewName {
		return jf.TextResult(fmt.Sprintf("Device '%s' renamed to '%s' (reported client name '%s').", args.DeviceID, args.NewName, reported))
	}
	return jf.TextResult(fmt.Sprintf("Device '%s' renamed to '%s'.", args.DeviceID, args.NewName))
}

func handleDeviceDelete(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.DevicesInput) *mcp.CallToolResult {
	var targetIDs []string
	seenID := map[string]bool{}
	for _, id := range append([]string{args.DeviceID}, args.DeviceIDs...) {
		if id != "" && !seenID[id] {
			seenID[id] = true
			targetIDs = append(targetIDs, id)
		}
	}
	if len(targetIDs) == 0 {
		return jf.ErrResult("device_id (or device_ids) is required for delete. Use 'list' to find device IDs.")
	}
	if len(targetIDs) > jf.MaxBatchItems {
		return jf.ErrResult("Too many devices in one delete call (%d given; maximum %d per batch).", len(targetIDs), jf.MaxBatchItems)
	}

	devices := make([]map[string]any, 0, len(targetIDs))
	for _, id := range targetIDs {
		dev, errRes := fetchDeviceInfo(ctx, client, id)
		if errRes != nil {
			return errRes
		}
		devices = append(devices, dev)
	}

	liveByDevice := fetchLiveSessionsByDeviceID(ctx, client)
	summaries := make([]string, 0, len(devices))
	for i, id := range targetIDs {
		summaries = append(summaries, formatDeviceDeleteSummary(id, devices[i], liveByDevice[id]))
	}

	var warning string
	if len(summaries) == 1 {
		warning = fmt.Sprintf("Remove device %s? Removing a device signs it out immediately so someone must sign in again to reconnect, does not block future sign-ins, and cannot be undone.", summaries[0])
	} else {
		warning = fmt.Sprintf("Remove %d devices (%s)? Removing these devices signs them out immediately so users must sign in again to reconnect, does not block future sign-ins, and cannot be undone.", len(summaries), strings.Join(summaries, "; "))
	}
	if result := jf.DestructiveGate(ctx, req, args.Confirm, warning); result != nil {
		return result
	}

	params := url.Values{"id": targetIDs}
	if err := client.Del(ctx, "/Devices", params); err != nil {
		return jf.WriteErrResult("Failed to delete device", err, "Check action='list' before retrying.")
	}
	if len(summaries) == 1 {
		return jf.TextResult(fmt.Sprintf("Device removed (%s). It is signed out and must sign in again to reconnect (future sign-ins are not blocked, and removal cannot be undone).", summaries[0]))
	}
	return jf.TextResult(fmt.Sprintf("Removed %d devices (%s). Each device is signed out and must sign in again to reconnect (future sign-ins are not blocked, and removal cannot be undone).", len(summaries), strings.Join(summaries, "; ")))
}

func fetchLiveSessionsByDeviceID(ctx context.Context, client jf.Client) map[string]string {
	out := map[string]string{}
	var sessions []map[string]any
	if err := client.Get(ctx, "/Sessions", nil, &sessions); err != nil {
		return out
	}
	for _, s := range sessions {
		devID := strings.TrimSpace(jf.GetString(s, "DeviceId"))
		if devID == "" {
			continue
		}
		user := strings.TrimSpace(jf.GetString(s, "UserName"))
		nowPlaying := jf.ToMap(s["NowPlayingItem"])
		playState := jf.ToMap(s["PlayState"])
		if len(nowPlaying) > 0 {
			title := jf.GetString(nowPlaying, "Name")
			verb := "playing"
			if jf.GetBool(playState, "IsPaused") {
				verb = "paused on"
			}
			if user != "" {
				out[devID] = fmt.Sprintf("live session active (%s %s '%s')", user, verb, title)
			} else {
				out[devID] = fmt.Sprintf("live session active (%s '%s')", verb, title)
			}
		} else if _, exists := out[devID]; !exists {
			if user != "" {
				out[devID] = fmt.Sprintf("live session connected (idle, user '%s')", user)
			} else {
				out[devID] = "live session connected (idle)"
			}
		}
	}
	return out
}

func formatDeviceDeleteSummary(deviceID string, dev map[string]any, liveSession string) string {
	reported := strings.TrimSpace(jf.GetString(dev, "Name"))
	custom := strings.TrimSpace(jf.GetString(dev, "CustomName"))
	display := reported
	if custom != "" {
		display = custom
	}
	if display == "" {
		display = deviceID
	}
	details := []string{fmt.Sprintf("ID '%s'", deviceID)}
	if custom != "" && reported != "" && reported != custom {
		details = append(details, fmt.Sprintf("reported name '%s'", reported))
	}
	if app := strings.TrimSpace(jf.GetString(dev, "AppName")); app != "" {
		if ver := strings.TrimSpace(jf.GetString(dev, "AppVersion")); ver != "" {
			details = append(details, fmt.Sprintf("app '%s %s'", app, ver))
		} else {
			details = append(details, fmt.Sprintf("app '%s'", app))
		}
	}
	if user := strings.TrimSpace(jf.GetString(dev, "LastUserName")); user != "" {
		details = append(details, fmt.Sprintf("last user '%s'", user))
	} else {
		details = append(details, "last user unknown")
	}
	if ts := jf.LocalDateTimePtr(jf.GetString(dev, "DateLastActivity")); ts != nil {
		details = append(details, fmt.Sprintf("last activity %s", *ts))
	} else {
		details = append(details, "last activity none recorded")
	}
	if liveSession != "" {
		details = append(details, liveSession)
	} else {
		details = append(details, "no active live session")
	}
	return fmt.Sprintf("'%s' (%s)", display, strings.Join(details, ", "))
}

func projectAPIKeyRow(m map[string]any, isCallerToken func(string) bool) map[string]any {
	rawTok := jf.GetString(m, "AccessToken")
	row := map[string]any{
		"access_token":  jf.MaskToken(rawTok),
		"app_name":      jf.GetString(m, "AppName"),
		"date_created":  jf.LocalDateTimePtr(jf.GetString(m, "DateCreated")),
		"last_activity": jf.LocalDateTimePtr(jf.GetString(m, "DateLastActivity")),
	}
	if isCallerToken != nil && isCallerToken(rawTok) {
		row["this_server"] = true
	}
	if revoked := jf.LocalDateTimePtr(jf.GetString(m, "DateRevoked")); revoked != nil {
		row["date_revoked"] = revoked
		row["is_active"] = false
	}
	return row
}

func handleCreateAPIKey(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.DevicesInput) *mcp.CallToolResult {
	if args.AppName == "" {
		return jf.ErrResult("app_name is required for create_api_key.")
	}
	preTokens := map[string]bool{}
	dupCount := 0
	var preKeys map[string]any
	if err := client.Get(ctx, "/Auth/Keys", nil, &preKeys); err == nil {
		for _, raw := range jf.ToSlice(preKeys["Items"]) {
			m := jf.ToMap(raw)
			if tok := jf.GetString(m, "AccessToken"); tok != "" {
				preTokens[tok] = true
			}
			if strings.EqualFold(strings.TrimSpace(jf.GetString(m, "AppName")), args.AppName) {
				dupCount++
			}
		}
	}

	warning := fmt.Sprintf("Create a new API key for application '%s'? Every Jellyfin API key grants full administrator access to the Jellyfin server and never expires.", args.AppName)
	if dupCount > 0 {
		warning += fmt.Sprintf(" Warning: %d existing API key(s) already use application name '%s'; duplicate names can be distinguished later by masked token tail or date_created.", dupCount, args.AppName)
	}
	if result := jf.DestructiveGate(ctx, req, args.Confirm, warning); result != nil {
		return result
	}

	params := url.Values{"app": {args.AppName}}
	if err := client.PostNoContent(ctx, "/Auth/Keys", params, nil); err != nil {
		return jf.WriteErrResult("Failed to create API key", err, "Check 'api_keys' before retrying.")
	}

	var postKeys map[string]any
	if err := client.Get(ctx, "/Auth/Keys", nil, &postKeys); err == nil {
		var matched map[string]any
		var matchedCreated time.Time
		var matchedIsNew bool
		for _, raw := range jf.ToSlice(postKeys["Items"]) {
			m := jf.ToMap(raw)
			if !strings.EqualFold(strings.TrimSpace(jf.GetString(m, "AppName")), args.AppName) {
				continue
			}
			tok := jf.GetString(m, "AccessToken")
			isNew := tok != "" && !preTokens[tok]
			created, _ := jf.ParseTime(jf.GetString(m, "DateCreated"))
			if matched == nil || (isNew && !matchedIsNew) || (isNew == matchedIsNew && created.After(matchedCreated)) {
				matched = m
				matchedCreated = created
				matchedIsNew = isNew
			}
		}
		if matched != nil {
			masked := jf.MaskToken(jf.GetString(matched, "AccessToken"))
			createdStr := "unknown"
			if ts := jf.LocalDateTimePtr(jf.GetString(matched, "DateCreated")); ts != nil {
				createdStr = *ts
			}
			return jf.TextResult(fmt.Sprintf("API key created for '%s' (masked token %s, created %s; full administrator access, never expires). Open Dashboard -> Administration -> API Keys in Jellyfin to copy the key ('api_keys' masks tokens).", args.AppName, masked, createdStr))
		}
	}
	return jf.TextResult(fmt.Sprintf("API key created for '%s' (full administrator access, never expires). Open Dashboard -> Administration -> API Keys in Jellyfin to copy the key ('api_keys' masks tokens).", args.AppName))
}

func handleRevokeAPIKey(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.DevicesInput, isCallerToken func(string) bool) *mcp.CallToolResult {
	token := args.Key
	appName := args.AppName
	dateCreated := args.DateCreated
	if token == "" && appName == "" {
		return jf.ErrResult("app_name (the key's application name from 'api_keys') or key (the full token or '...XXXX' last-4 tail) is required.")
	}
	// DELETE /Auth/Keys/{key} returns 204 even when no key matches, so
	// always resolve against GET /Auth/Keys before prompting or deleting.
	var result map[string]any
	if err := client.Get(ctx, "/Auth/Keys", nil, &result); err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err)
	}
	rawKeys := jf.ToSlice(result["Items"])
	matched, errRes := matchAPIKeyForRevoke(rawKeys, token, appName, dateCreated)
	if errRes != nil {
		return errRes
	}
	token = jf.GetString(matched, "AccessToken")
	appName = strings.TrimSpace(jf.GetString(matched, "AppName"))
	if appName == "" {
		appName = maskSecretToken(token)
	}

	dateParts := []string{"token " + maskSecretToken(token)}
	if created := jf.LocalDateTimePtr(jf.GetString(matched, "DateCreated")); created != nil {
		dateParts = append(dateParts, "created "+*created)
	}
	if lastUsed := jf.LocalDateTimePtr(jf.GetString(matched, "DateLastActivity")); lastUsed != nil {
		dateParts = append(dateParts, "last used "+*lastUsed)
	} else {
		dateParts = append(dateParts, "last used never")
	}
	meta := " (" + strings.Join(dateParts, ", ") + ")"

	warning := fmt.Sprintf("Revoke the API key '%s'%s? Revocation cannot be undone, and any client using it loses access immediately.", appName, meta)
	if isCallerToken != nil && isCallerToken(token) {
		warning = fmt.Sprintf("Revoke the API key '%s'%s? Warning: this is the JELLYFIN_API_KEY currently used by this MCP server, so revoking it cannot be undone and immediately locks out this MCP connection as well as any other client using it.", appName, meta)
	}
	if result := jf.DestructiveGate(ctx, req, args.Confirm, warning); result != nil {
		return result
	}
	endpoint := fmt.Sprintf("/Auth/Keys/%s", jf.SanitizeID(token))
	if err := client.Del(ctx, endpoint, nil); err != nil {
		return jf.WriteErrResult("Failed to revoke API key", err, "Check 'api_keys' before retrying.")
	}
	return jf.TextResult(fmt.Sprintf("API key '%s' revoked (token %s; revocation cannot be undone).", appName, maskSecretToken(token)))
}

// maskSecretToken masks a secret token for error or preview text, never
// returning a short token in full.
func maskSecretToken(token string) string {
	if token == "" {
		return "..."
	}
	return jf.MaskToken(token)
}

func parseMaskedTailSelector(token string) (string, bool) {
	if strings.HasPrefix(token, "...") {
		tail := strings.TrimSpace(strings.TrimPrefix(token, "..."))
		return tail, len(tail) >= jf.TokenRevealChars && len(tail) <= 8
	}
	if strings.HasPrefix(token, "…") {
		tail := strings.TrimSpace(strings.TrimPrefix(token, "…"))
		return tail, len(tail) >= jf.TokenRevealChars && len(tail) <= 8
	}
	if len(token) == jf.TokenRevealChars {
		return token, true
	}
	return "", false
}

func matchesKeyDateSelector(m map[string]any, selector string) bool {
	raw := strings.TrimSpace(jf.GetString(m, "DateCreated"))
	if raw != "" && (strings.EqualFold(raw, selector) || strings.HasPrefix(strings.ToLower(raw), strings.ToLower(selector))) {
		return true
	}
	if loc := jf.LocalDateTimePtr(raw); loc != nil {
		if strings.EqualFold(*loc, selector) || strings.HasPrefix(strings.ToLower(*loc), strings.ToLower(selector)) {
			return true
		}
	}
	return false
}

func describeKeyCandidate(m map[string]any) string {
	tok := maskSecretToken(jf.GetString(m, "AccessToken"))
	created := "created unknown"
	if ts := jf.LocalDateTimePtr(jf.GetString(m, "DateCreated")); ts != nil {
		created = "created " + *ts
	}
	used := "last_activity null"
	if ts := jf.LocalDateTimePtr(jf.GetString(m, "DateLastActivity")); ts != nil {
		used = "last_activity " + *ts
	}
	return fmt.Sprintf("%s (%s, %s)", tok, created, used)
}

// matchAPIKeyForRevoke resolves a revoke_api_key target against GET /Auth/Keys,
// verifying full tokens or masked last-4 tails exist and rejecting mismatches before gating.
func matchAPIKeyForRevoke(rawKeys []any, token, appName, dateCreated string) (map[string]any, *mcp.CallToolResult) {
	if token != "" {
		for _, raw := range rawKeys {
			m := jf.ToMap(raw)
			if jf.GetString(m, "AccessToken") == token {
				realApp := strings.TrimSpace(jf.GetString(m, "AppName"))
				if appName != "" && realApp != "" && !strings.EqualFold(realApp, appName) {
					return nil, jf.ErrResult("Token '%s' belongs to API key '%s', not '%s'. Confirm which key to revoke before retrying. No keys changed.", maskSecretToken(token), realApp, appName)
				}
				if dateCreated != "" && !matchesKeyDateSelector(m, dateCreated) {
					return nil, jf.ErrResult("Token '%s' does not match date_created '%s'. Check 'api_keys' before retrying. No keys changed.", maskSecretToken(token), dateCreated)
				}
				return m, nil
			}
		}

		if tail, ok := parseMaskedTailSelector(token); ok {
			var tailMatches []map[string]any
			var wrongApp []string
			for _, raw := range rawKeys {
				m := jf.ToMap(raw)
				full := jf.GetString(m, "AccessToken")
				if len(full) <= jf.TokenMaskMinLen || !strings.EqualFold(full[len(full)-len(tail):], tail) {
					continue
				}
				realApp := strings.TrimSpace(jf.GetString(m, "AppName"))
				if appName != "" && realApp != "" && !strings.EqualFold(realApp, appName) {
					wrongApp = append(wrongApp, realApp)
					continue
				}
				if dateCreated != "" && !matchesKeyDateSelector(m, dateCreated) {
					continue
				}
				tailMatches = append(tailMatches, m)
			}
			if len(tailMatches) == 1 {
				return tailMatches[0], nil
			}
			if len(tailMatches) > 1 {
				cands := make([]string, 0, len(tailMatches))
				for _, m := range tailMatches {
					cands = append(cands, describeKeyCandidate(m))
				}
				return nil, jf.ErrResult("%d API keys share token tail '...%s': %s. Pass date_created or the full token to disambiguate; retrying with confirm will not help. No keys changed.", len(tailMatches), tail, strings.Join(cands, "; "))
			}
			if len(wrongApp) > 0 {
				return nil, jf.ErrResult("Token tail '...%s' belongs to API key '%s', not '%s'. Confirm which key to revoke before retrying. No keys changed.", tail, wrongApp[0], appName)
			}
			return nil, jf.ErrResult("No API key matches token '...%s'. Check 'api_keys' to inspect existing keys. No keys changed.", tail)
		}

		masked := maskSecretToken(token)
		if appName != "" {
			for _, raw := range rawKeys {
				m := jf.ToMap(raw)
				realApp := strings.TrimSpace(jf.GetString(m, "AppName"))
				if realApp != "" && strings.EqualFold(realApp, appName) {
					return nil, jf.ErrResult("No API key matches token '%s'. An API key named '%s' exists with a different token; confirm with the user before revoking '%s' by app_name. No keys changed.", masked, realApp, realApp)
				}
			}
			return nil, jf.ErrResult("No API key matches token '%s' or application name '%s'. Check the token and application name, or use 'api_keys' to inspect existing keys. No keys changed.", masked, appName)
		}
		return nil, jf.ErrResult("No API key matches token '%s'. Check the token, or use 'api_keys' to inspect existing keys. No keys changed.", masked)
	}

	var allAppMatches []map[string]any
	for _, raw := range rawKeys {
		m := jf.ToMap(raw)
		if strings.EqualFold(strings.TrimSpace(jf.GetString(m, "AppName")), appName) {
			allAppMatches = append(allAppMatches, m)
		}
	}
	if len(allAppMatches) == 0 {
		return nil, jf.ErrResult("No API key is named '%s'. Use 'api_keys' to see the names. No keys changed.", appName)
	}

	matches := allAppMatches
	if dateCreated != "" {
		matches = nil
		for _, m := range allAppMatches {
			if matchesKeyDateSelector(m, dateCreated) {
				matches = append(matches, m)
			}
		}
		if len(matches) == 0 {
			cands := make([]string, 0, len(allAppMatches))
			for _, m := range allAppMatches {
				cands = append(cands, describeKeyCandidate(m))
			}
			return nil, jf.ErrResult("No API key named '%s' matches date_created '%s' (candidates: %s). No keys changed.", appName, dateCreated, strings.Join(cands, "; "))
		}
	}

	if len(matches) == 1 {
		return matches[0], nil
	}
	realApp := strings.TrimSpace(jf.GetString(matches[0], "AppName"))
	if realApp == "" {
		realApp = appName
	}
	cands := make([]string, 0, len(matches))
	for _, m := range matches {
		cands = append(cands, describeKeyCandidate(m))
	}
	return nil, jf.ErrResult("%d API keys are named '%s': %s. Pass key with the '...XXXX' last-4 tail (or full token) or pass date_created to select one; retrying with confirm will not help. No keys changed.", len(matches), realApp, strings.Join(cands, "; "))
}

// deviceDetail projects a DeviceInfoDto to its safe, compact fields, omitting
// any session AccessToken and raw Capabilities/DeviceProfile payload.
func deviceDetail(m map[string]any) map[string]any {
	reported := strings.TrimSpace(jf.GetString(m, "Name"))
	custom := strings.TrimSpace(jf.GetString(m, "CustomName"))
	name := reported
	if custom != "" {
		name = custom
	}
	out := map[string]any{
		"id":            jf.GetString(m, "Id"),
		"name":          name,
		"app_name":      jf.GetString(m, "AppName"),
		"app_version":   jf.GetString(m, "AppVersion"),
		"last_user":     jf.GetString(m, "LastUserName"),
		"last_activity": jf.LocalDateTimePtr(jf.GetString(m, "DateLastActivity")),
	}
	if custom != "" && reported != "" && custom != reported {
		out["reported_name"] = reported
	}
	return out
}
