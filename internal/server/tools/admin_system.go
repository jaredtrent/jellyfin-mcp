package tools

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

func RegisterAdminSystemTools(server *mcp.Server, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool) {
	if enabled("jellyfin_system_info", AnnotReadOnly) {
		sysActions := MultiActionCatalogs["jellyfin_system_info"]
		mcp.AddTool(server, &mcp.Tool{
			Name:  "jellyfin_system_info",
			Title: "System Info",
			InputSchema: jf.WithEnums[jf.SystemInfoInput](map[string][]any{
				"action":     sysActions.AllEnum(),
				"log_type":   {"main", "ffmpeg", "all"},
				"sort_by":    {"date", "name", "type", "severity"},
				"sort_order": {"ascending", "descending"},
			}),
			OutputSchema: jf.SchemaFor[jf.SystemInfoOutput](),
			Description: "Inspect server software identity, UTC clock, and restart state (info returns server_name, version, server_utc_time, has_pending_restart, and self-reported unverified local_address; always call info first for server or hardware/spec asks so you report server_name and version alongside the gap that Jellyfin does not expose OS, architecture, CPU, RAM, uptime, or update availability), aggregate health (health_check), filesystem space (storage), reachability from this MCP server (ping; external reachability cannot be tested here, so do not call ping for external reachability asks — inspect jellyfin_server get_config_section key='network' instead), connected-account identity, accessible library names, parental limit, and Jellyfin account permission flags (whoami; ALWAYS call whoami first whenever asked who is connected or whether the connected account can delete media, stream remotely, download, or transcode — even when --disable-destructive is active — and distinguish Jellyfin account permissions from MCP connection flags), paged activity events (activity_log, supporting start_index, contains text search, has_user_id=false for system events, and days lookback), and redacted server or FFmpeg logs (logs and log_file, " +
				fmt.Sprintf("up to %d entries and ~%d chars per call).", jf.LogFileMaxEntries, jf.LogFileMaxChars),
			Annotations: AnnotReadOnly,
		}, func(ctx context.Context, req *mcp.CallToolRequest, args jf.SystemInfoInput) (*mcp.CallToolResult, *jf.SystemInfoOutput, error) {
			args.UserID = strings.TrimSpace(args.UserID)
			if errRes := validateSystemInfoParams(args); errRes != nil {
				return errRes, nil, nil
			}
			switch args.Action {
			case "whoami":
				return handleSystemWhoami(ctx, client)
			case "info":
				return handleSystemInfo(ctx, client)
			case "storage":
				return handleStorage(ctx, client)
			case "activity_log":
				return handleActivityLog(ctx, client, args)
			case "ping":
				return handleSystemPing(ctx, client)
			case "logs":
				return handleLogsList(ctx, client, args)
			case "log_file":
				return handleLogFile(ctx, client, args)
			case "health_check":
				return handleHealthCheck(ctx, client)
			default:
				return sysActions.InvalidActionErr(args.Action), nil, nil
			}
		})
	}
}

func handleSystemWhoami(ctx context.Context, client jf.Client) (*mcp.CallToolResult, *jf.SystemInfoOutput, error) {
	userID, err := client.GetUserID(ctx)
	if err != nil {
		return apiErr("resolve connected user", err), nil, nil
	}
	var user map[string]any
	endpoint := fmt.Sprintf("/Users/%s", jf.SanitizeID(userID))
	if err := client.Get(ctx, endpoint, nil, &user); err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	who := &jf.WhoamiInfo{
		UserID:   userID,
		Username: jf.GetString(user, "Name"),
	}
	if policy := jf.ToMap(user["Policy"]); policy != nil {
		isAdmin := jf.GetBool(policy, "IsAdministrator")
		isDisabled := jf.GetBool(policy, "IsDisabled")
		enableAll := jf.GetBool(policy, "EnableAllFolders")
		who.IsAdmin = &isAdmin
		who.IsDisabled = &isDisabled
		who.EnableAllFolders = &enableAll
		ids := jf.ToStringSlice(policy["EnabledFolders"])
		var libs []map[string]any
		if (enableAll || len(ids) > 0) && client.Get(ctx, "/Library/VirtualFolders", nil, &libs) == nil && len(libs) > 0 {
			libTot := len(libs)
			who.LibraryTotal = &libTot
			if enableAll {
				typedFolders := make([]jf.WhoamiFolderRef, 0, len(libs))
				for _, lib := range libs {
					nm := jf.GetString(lib, "Name")
					id := jf.GetString(lib, "ItemId")
					typedFolders = append(typedFolders, jf.WhoamiFolderRef{ID: id, Name: nm})
				}
				who.EnabledFolders = typedFolders
			} else {
				nameMap := make(map[string]string, len(libs))
				for _, lib := range libs {
					nameMap[jf.GetString(lib, "ItemId")] = jf.GetString(lib, "Name")
				}
				typedFolders := make([]jf.WhoamiFolderRef, 0, len(ids))
				for _, id := range ids {
					nm := nameMap[id]
					typedFolders = append(typedFolders, jf.WhoamiFolderRef{ID: id, Name: nm})
				}
				who.EnabledFolders = typedFolders
				if len(typedFolders) == len(libs) {
					who.LibrariesSummary = fmt.Sprintf("%d of %d configured libraries enabled (all configured libraries)", len(typedFolders), len(libs))
				} else {
					who.LibrariesSummary = fmt.Sprintf("%d of %d configured libraries enabled", len(typedFolders), len(libs))
				}
			}
		} else if len(ids) > 0 {
			who.EnabledFolderIDs = ids
		}
		who.Permissions = buildWhoamiPermissions(policy)
		if mr := jf.GetIntPtr(policy, "MaxParentalRating"); mr != nil {
			who.MaxParentalRating = mr
		} else {
			who.ParentalUnrestricted = true
		}
		if sub := jf.GetIntPtr(policy, "MaxParentalSubRating"); sub != nil {
			who.MaxParentalSubRating = sub
		}
	}
	if la := jf.GetString(user, "LastActivityDate"); la != "" {
		who.LastActivity = jf.LocalDateTime(la)
	}
	if ll := jf.GetString(user, "LastLoginDate"); ll != "" {
		who.LastLogin = jf.LocalDateTime(ll)
	}
	if jf.DestructiveDisabled(ctx) {
		who.MCPConnectionNote = "This jellyfin-mcp connection runs with --disable-destructive, so destructive MCP actions (such as deleting items, disabling or uninstalling plugins, restarting or shutting down the server, or changing policies and settings) are refused on this connection regardless of Jellyfin account permissions."
	}
	return nil, &jf.SystemInfoOutput{
		Action:      "whoami",
		ActionScope: "Current user",
		Whoami:      who,
	}, nil
}

func handleSystemInfo(ctx context.Context, client jf.Client) (*mcp.CallToolResult, *jf.SystemInfoOutput, error) {
	var info map[string]any
	if err := client.Get(ctx, "/System/Info", nil, &info); err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	// SystemInfo's OperatingSystem, OperatingSystemDisplayName,
	// CanSelfRestart, and HasUpdateAvailable are obsolete. The server
	// never sets them, so they carry only their defaults and are not
	// reported.
	wizardDone := jf.GetBool(info, "StartupWizardCompleted")
	pendingRestart := jf.GetBool(info, "HasPendingRestart")
	out := &jf.SystemInfoOutput{
		Action:                 "info",
		ServerName:             jf.GetString(info, "ServerName"),
		Version:                jf.GetString(info, "Version"),
		ID:                     jf.GetString(info, "Id"),
		StartupWizardCompleted: &wizardDone,
		HasPendingRestart:      &pendingRestart,
		ScopeNote:              "Jellyfin's /System/Info reports software identity (server_name, version, and local_address, which is self-reported by Jellyfin and not verified for reachability) and restart state only; OS, architecture, CPU, RAM, process uptime, and server update availability are not exposed by the Jellyfin API.",
		IsShuttingDown:         jf.GetBool(info, "IsShuttingDown"),
		CompletedInstallations: formatCompletedInstallations(info["CompletedInstallations"]),
		LocalAddress:           jf.GetString(info, "LocalAddress"),
		PackageName:            jf.GetString(info, "PackageName"),
	}
	var utcResp map[string]any
	if err := client.Get(ctx, "/GetUtcTime", nil, &utcResp); err == nil && utcResp != nil {
		if utc := cmp.Or(jf.GetString(utcResp, "ResponseTransmissionTime"), jf.GetString(utcResp, "RequestReceptionTime")); utc != "" {
			out.ServerUTCTime = utc
		}
	}
	return nil, out, nil
}

func handleSystemPing(ctx context.Context, client jf.Client) (*mcp.CallToolResult, *jf.SystemInfoOutput, error) {
	if err := client.PostNoContent(ctx, "/System/Ping", nil, nil); err != nil {
		return apiErr("ping server", err), nil, nil
	}
	pingMsg := "Scope limit: unauthenticated /System/Ping checks only this MCP server's link to Jellyfin (API key validity and external network reachability outside this LAN cannot be tested from here; check jellyfin_server action='get_config_section' key='network' for configured remote-access settings). Result: Jellyfin is responsive and reachable from this MCP server."
	return nil, &jf.SystemInfoOutput{
		Action:  "ping",
		Message: pingMsg,
	}, nil
}

var systemStorageFolders = []struct {
	key  string
	role string
}{
	{"ProgramDataFolder", "program_data"},
	{"WebFolder", "web"},
	{"ImageCacheFolder", "image_cache"},
	{"CacheFolder", "cache"},
	{"LogFolder", "logs"},
	{"InternalMetadataFolder", "metadata"},
	{"TranscodingTempFolder", "transcoding_temp"},
}

type storageFolder struct {
	Path      string
	Roles     []string
	Libraries []string
}

type storageMount struct {
	SortKey     string
	DeviceID    string
	StorageType string
	FreeSpace   int64
	UsedSpace   int64
	UsedKnown   bool
	Folders     []*storageFolder
	folderByKey map[string]*storageFolder
}

func collectStorageMounts(info map[string]any) ([]*storageMount, []string) {
	byKey := make(map[string]*storageMount)
	var uncreated []string
	seenUncreated := make(map[string]bool)

	addFolder := func(folder map[string]any, role, libName string) {
		if folder == nil {
			return
		}
		path := jf.GetString(folder, "Path")
		if path == "" {
			return
		}
		freeSpace := jf.GetInt64(folder, "FreeSpace")
		if freeSpace < 0 {
			label := role
			if label == "" && libName != "" {
				label = "library: " + libName
			}
			desc := path
			if label != "" {
				desc = fmt.Sprintf("%s (%s)", path, label)
			}
			if !seenUncreated[desc] {
				seenUncreated[desc] = true
				uncreated = append(uncreated, desc)
			}
			return
		}
		deviceID := jf.GetString(folder, "DeviceId")
		mountKey := cmp.Or(deviceID, path)
		m, ok := byKey[mountKey]
		if !ok {
			m = &storageMount{
				SortKey:     mountKey,
				DeviceID:    deviceID,
				StorageType: jf.GetString(folder, "StorageType"),
				FreeSpace:   freeSpace,
				folderByKey: make(map[string]*storageFolder),
			}
			if rawUsed, hasUsed := folder["UsedSpace"]; hasUsed && rawUsed != nil {
				if u := jf.GetInt64(folder, "UsedSpace"); u >= 0 {
					m.UsedSpace = u
					m.UsedKnown = true
				}
			}
			byKey[mountKey] = m
		}
		sf, exists := m.folderByKey[path]
		if !exists {
			sf = &storageFolder{Path: path}
			m.folderByKey[path] = sf
			m.Folders = append(m.Folders, sf)
		}
		if role != "" && !slices.Contains(sf.Roles, role) {
			sf.Roles = append(sf.Roles, role)
		}
		if libName != "" && !slices.Contains(sf.Libraries, libName) {
			sf.Libraries = append(sf.Libraries, libName)
		}
	}

	for _, sys := range systemStorageFolders {
		addFolder(jf.ToMap(info[sys.key]), sys.role, "")
	}
	for _, lib := range jf.ToSlice(info["Libraries"]) {
		lm := jf.ToMap(lib)
		libName := jf.GetString(lm, "Name")
		for _, f := range jf.ToSlice(lm["Folders"]) {
			addFolder(jf.ToMap(f), "", libName)
		}
	}

	mounts := make([]*storageMount, 0, len(byKey))
	for _, m := range byKey {
		mounts = append(mounts, m)
	}
	sort.Slice(mounts, func(i, j int) bool {
		if mounts[i].FreeSpace != mounts[j].FreeSpace {
			return mounts[i].FreeSpace < mounts[j].FreeSpace
		}
		if mounts[i].UsedKnown && mounts[j].UsedKnown && mounts[i].UsedSpace != mounts[j].UsedSpace {
			return mounts[i].UsedSpace > mounts[j].UsedSpace
		}
		return mounts[i].SortKey < mounts[j].SortKey
	})
	return mounts, uncreated
}

func handleStorage(ctx context.Context, client jf.Client) (*mcp.CallToolResult, *jf.SystemInfoOutput, error) {
	var info map[string]any
	if err := client.Get(ctx, "/System/Info/Storage", nil, &info); err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	mounts, uncreated := collectStorageMounts(info)
	if len(mounts) == 0 && len(uncreated) == 0 {
		empty := make([]jf.StorageMountInfo, 0)
		return nil, &jf.SystemInfoOutput{
			Action:        "storage",
			ActionScope:   "Storage (0 filesystem mounts)",
			StorageMounts: &empty,
		}, nil
	}
	freeCounts := make(map[int64]int, len(mounts))
	for _, m := range mounts {
		if m.FreeSpace > 0 {
			freeCounts[m.FreeSpace]++
		}
	}
	hasSharedPool := false
	mountList := make([]jf.StorageMountInfo, 0, len(mounts))
	for _, m := range mounts {
		folders := make([]jf.StorageFolderEntry, 0, len(m.Folders))
		for _, sf := range m.Folders {
			fe := jf.StorageFolderEntry{Path: sf.Path}
			if len(sf.Roles) == 1 {
				fe.Role = sf.Roles[0]
			} else if len(sf.Roles) > 1 {
				fe.Roles = sf.Roles
			}
			if len(sf.Libraries) == 1 {
				fe.Library = sf.Libraries[0]
			} else if len(sf.Libraries) > 1 {
				fe.Libraries = sf.Libraries
			}
			folders = append(folders, fe)
		}
		entry := jf.StorageMountInfo{
			DeviceID:    m.DeviceID,
			StorageType: m.StorageType,
			Free:        jf.FormatByteSize(m.FreeSpace),
			FreeBytes:   m.FreeSpace,
			Folders:     folders,
		}
		if m.UsedKnown {
			totalBytes := m.FreeSpace + m.UsedSpace
			usedBytes := m.UsedSpace
			entry.Used = jf.FormatByteSize(m.UsedSpace)
			entry.UsedBytes = &usedBytes
			entry.Total = jf.FormatByteSize(totalBytes)
			entry.TotalBytes = &totalBytes
			if totalBytes > 0 {
				pct := math.Round(float64(m.UsedSpace)*1000/float64(totalBytes)) / 10
				entry.UsedPercent = &pct
			}
		}
		if m.FreeSpace < jf.LowStorageThreshold {
			entry.LowSpace = true
		}
		if m.FreeSpace > 0 && freeCounts[m.FreeSpace] > 1 {
			entry.SharedPoolFree = true
			hasSharedPool = true
		}
		mountList = append(mountList, entry)
	}
	notes := []string{
		"Free, used, and total figures are filesystem-level totals for each mount (device_id), not individual folder sizes; folders listed under the same mount share its space.",
	}
	if hasSharedPool {
		notes = append(notes, "Mounts marked shared_pool_free=true report the same underlying pool free_bytes, so do not add their free space together.")
	}
	if len(uncreated) > 0 {
		notes = append(notes, fmt.Sprintf("Configured folders not yet created on disk: %s.", strings.Join(uncreated, ", ")))
	}
	notes = append(notes, "Per-library media file sizes are reported by jellyfin_analytics (action=\"library_size\", on the find-media toolset), not by storage.")
	header := fmt.Sprintf("Storage (%d filesystem %s, sorted by lowest free space)", len(mountList), plural(len(mountList), "mount", "mounts"))
	return nil, &jf.SystemInfoOutput{
		Action:        "storage",
		ActionScope:   header,
		StorageMounts: &mountList,
		Notes:         notes,
	}, nil
}

// activitySorts maps the activity_log sort_by values to Jellyfin's fields.
var activitySorts = map[string]string{"date": "DateCreated", "name": "Name", "type": "Type", "severity": "LogSeverity"}

func handleActivityLog(ctx context.Context, client jf.Client, args jf.SystemInfoInput) (*mcp.CallToolResult, *jf.SystemInfoOutput, error) {
	if args.StartIndex != nil && *args.StartIndex < 0 {
		return jf.ErrResult("start_index must be 0 or greater (got %d).", *args.StartIndex), nil, nil
	}
	if args.Days != nil && *args.Days <= 0 {
		return jf.ErrResult("days must be 1 or greater (got %d).", *args.Days), nil, nil
	}
	if args.Days != nil && strings.TrimSpace(args.MinDate) != "" {
		return jf.ErrResult("pass either days or min_date for activity_log, not both."), nil, nil
	}
	if args.HasUserID != nil && !*args.HasUserID && args.UserID != "" {
		return jf.ErrResult("has_user_id=false (system events only) cannot be combined with user_id=%q.", args.UserID), nil, nil
	}
	resolvedUserID := args.UserID
	resolvedUsername := ""
	if resolvedUserID != "" {
		uid, uname, err := jf.ResolveUserWithName(ctx, client, resolvedUserID)
		if err != nil {
			return jf.ResolveErrResult(err), nil, nil
		}
		resolvedUserID = uid
		resolvedUsername = strings.TrimSpace(uname)
	}
	startIdx := 0
	if args.StartIndex != nil {
		startIdx = *args.StartIndex
	}
	contains := strings.TrimSpace(args.Contains)
	typeArg := strings.TrimSpace(args.Type)
	q := jf.ActivityQuery{
		Type:       typeArg,
		Contains:   contains,
		ItemID:     strings.TrimSpace(args.ItemID),
		UserID:     resolvedUserID,
		Username:   resolvedUsername,
		HasUserID:  args.HasUserID,
		StartIndex: startIdx,
		Limit:      jf.ClampInt(args.Limit, 50, jf.MaxLimitCap),
	}
	var filters []string
	if args.Days != nil {
		now := time.Now().In(time.Local)
		todayMidnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
		q.MinDate = todayMidnight.AddDate(0, 0, -(*args.Days - 1))
		filters = append(filters, fmt.Sprintf("last %d %s (since %s)", *args.Days, plural(*args.Days, "day", "days"), q.MinDate.Format("2006-01-02")))
	} else if args.MinDate != "" {
		t, _, err := parseDateArg("min_date", args.MinDate)
		if err != nil {
			return jf.ErrResult("%v", err), nil, nil
		}
		q.MinDate = t
		filters = append(filters, "since "+args.MinDate)
	}
	var futureMaxDateNote string
	if args.MaxDate != "" {
		t, err := parseMaxDateArg("max_date", args.MaxDate)
		if err != nil {
			return jf.ErrResult("%v", err), nil, nil
		}
		q.MaxDate = t
		filters = append(filters, "until "+args.MaxDate)
		now := time.Now().In(time.Local)
		tomorrowEnd := time.Date(now.Year(), now.Month(), now.Day(), 23, 59, 59, 999999999, time.Local).AddDate(0, 0, 1)
		if t.After(tomorrowEnd) {
			futureMaxDateNote = fmt.Sprintf(" Note: max_date (%s) is in the future relative to today (%s); activity_log holds past events only.", args.MaxDate, now.Format("2006-01-02"))
		}
	}
	if !q.MinDate.IsZero() && !q.MaxDate.IsZero() && q.MinDate.After(q.MaxDate) {
		return jf.ErrResult("min_date (%s) is later than max_date (%s)", args.MinDate, args.MaxDate), nil, nil
	}
	parsedSevs, badSev := parseActivitySeverities(args.Severity)
	if badSev != "" {
		return jf.ErrResult("severity for activity_log must be one or more of %s (or shorthands warn+error, warn, error), separated by commas, not %q", strings.Join(jf.ActivitySeverities, ", "), badSev), nil, nil
	}
	q.Severities = parsedSevs
	if len(q.Severities) > 0 {
		filters = append(filters, "severity="+strings.Join(q.Severities, ","))
	}
	sortBy := strings.ToLower(cmp.Or(args.SortBy, "date"))
	q.SortBy = activitySorts[sortBy]
	if q.SortBy == "" {
		return jf.ErrResult("sort_by for activity_log must be date, name, type, or severity, not %q", args.SortBy), nil, nil
	}
	switch strings.ToLower(strings.TrimSpace(args.SortOrder)) {
	case "":
		// Names and types read best A to Z; dates and severities, the most
		// recent or most severe first.
		q.Ascending = sortBy == "name" || sortBy == "type"
	case "ascending", "asc":
		q.Ascending = true
	case "descending", "desc":
	default:
		return jf.ErrResult("sort_order must be ascending or descending, not %q", args.SortOrder), nil, nil
	}
	if q.ItemID != "" && !jf.IsJellyfinID(q.ItemID) {
		return jf.ErrResult("item_id must be a Jellyfin item ID of 32 hexadecimal digits, with or without dashes, not %q (use contains=%q to search activity entry names and overviews by text).", args.ItemID, args.ItemID), nil, nil
	}
	for _, f := range []struct{ name, value string }{{"type", typeArg}, {"contains", contains}, {"item_id", q.ItemID}, {"user_id", args.UserID}} {
		if f.value != "" {
			filters = append(filters, f.name+"="+f.value)
		}
	}
	if args.HasUserID != nil {
		if *args.HasUserID {
			filters = append(filters, "has_user_id=true (user events only)")
		} else {
			filters = append(filters, "has_user_id=false (system events only)")
		}
	}

	found, err := jf.QueryActivity(ctx, client, q)
	if err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	redactedCount := 0
	entries := make([]jf.ActivityEntryInfo, 0, len(found.Entries))
	for _, m := range found.Entries {
		nameVal, nr := jf.RedactLogCredentials(jf.GetString(m, "Name"))
		redactedCount += nr
		entry := jf.ActivityEntryInfo{
			Date:     jf.LocalDateTime(jf.GetString(m, "Date")),
			Name:     nameVal,
			Type:     jf.GetString(m, "Type"),
			Severity: jf.GetString(m, "Severity"),
		}
		rawOverview := jf.GetString(m, "Overview")
		if rawOverview != "" {
			redOv, r := jf.RedactLogCredentials(rawOverview)
			redactedCount += r
			entry.Overview = jf.Truncate(redOv, jf.OverviewMaxLen)
		}
		if shortOverview := jf.GetString(m, "ShortOverview"); shortOverview != "" && shortOverview != rawOverview {
			redShort, r := jf.RedactLogCredentials(shortOverview)
			redactedCount += r
			entry.ShortOverview = jf.Truncate(redShort, jf.OverviewMaxLen)
		}
		if uid := jf.GetString(m, "UserId"); uid != "" && strings.Trim(uid, "0-") != "" {
			entry.UserID = uid
		}
		if itemID := jf.GetString(m, "ItemId"); itemID != "" && strings.Trim(itemID, "0-") != "" {
			entry.ItemID = itemID
		}
		entries = append(entries, entry)
	}
	totalPrefix := ""
	if found.TotalIsLowerBound {
		totalPrefix = "at least "
	}
	var countClause string
	switch {
	case startIdx > 0:
		countClause = fmt.Sprintf("showing %d from start_index=%d of %s%d entries", len(entries), startIdx, totalPrefix, found.Total)
	case found.Total > len(entries):
		countClause = fmt.Sprintf("showing %d of %s%d entries", len(entries), totalPrefix, found.Total)
	default:
		countClause = fmt.Sprintf("%d entries", len(entries))
	}
	header := fmt.Sprintf("Activity log (%s", countClause)
	if len(filters) > 0 {
		header += ", " + strings.Join(filters, ", ")
	}
	if sortBy != "date" || q.Ascending {
		order := "descending"
		if q.Ascending {
			order = "ascending"
		}
		header += fmt.Sprintf(", sorted by %s %s", sortBy, order)
	}
	header += ")"
	var notes []string
	if (startIdx+len(entries) < found.Total || found.TotalIsLowerBound) && len(entries) > 0 {
		notes = append(notes, fmt.Sprintf("More entries may exist: pass start_index=%d (keep sort_order='descending') to fetch the next older page.", startIdx+len(entries)))
	}
	if len(entries) == 0 && typeArg != "" && contains == "" {
		notes = append(notes, fmt.Sprintf("0 entries matched event type code %q. 'type' filters internal Jellyfin event codes (such as VideoPlaybackStopped, AuthenticationFailed, TaskCompleted, PluginInstalled), not title or message text; pass contains=%q (and omit type) to search entry names and overviews.", typeArg, typeArg))
	}
	if found.Capped {
		notes = append(notes, fmt.Sprintf("Only the %d most recent entries were examined, so older matches may be missing. Narrow the dates with min_date and max_date to reach them.", max(jf.ActivityLogLookback, startIdx+q.Limit)))
	}
	if redactedCount > 0 {
		notes = append(notes, fmt.Sprintf("%d credential %s redacted.", redactedCount, plural(redactedCount, "value", "values")))
	}
	if futureMaxDateNote != "" {
		notes = append(notes, strings.TrimSpace(futureMaxDateNote))
	}
	shown := len(entries)
	tot := found.Total
	var nextStart *int
	if (startIdx+shown < found.Total || found.TotalIsLowerBound) && shown > 0 {
		ns := startIdx + shown
		nextStart = &ns
	}
	return nil, &jf.SystemInfoOutput{
		Action:          "activity_log",
		ActionScope:     header,
		TotalCount:      &tot,
		Shown:           &shown,
		NextStartIndex:  nextStart,
		ActivityEntries: &entries,
		Notes:           notes,
	}, nil
}

func formatCompletedInstallations(raw any) []string {
	items := jf.ToSlice(raw)
	if len(items) == 0 {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		m := jf.ToMap(it)
		if m == nil {
			continue
		}
		name := jf.GetString(m, "Name")
		ver := jf.GetString(m, "Version")
		switch {
		case name != "" && ver != "":
			out = append(out, fmt.Sprintf("%s (%s)", name, ver))
		case name != "":
			out = append(out, name)
		}
	}
	return out
}

func validateSystemInfoParams(args jf.SystemInfoInput) *mcp.CallToolResult {
	act := args.Action
	validActions := []string{"whoami", "info", "storage", "activity_log", "ping", "logs", "log_file", "health_check"}
	if !slices.Contains(validActions, act) {
		return nil
	}
	if args.UserID != "" && act != "activity_log" {
		if act == "whoami" {
			return jf.ErrResult("user_id is not supported for whoami, which always reports the server's configured user (use jellyfin_users action=get with user_id to inspect another user).")
		}
		return jf.ErrResult("user_id is only supported for activity_log, not %s.", act)
	}
	if strings.TrimSpace(args.Name) != "" && act != "log_file" {
		return jf.ErrResult("name is only supported for log_file, not %s.", act)
	}
	if strings.TrimSpace(args.LogType) != "" && act != "logs" {
		return jf.ErrResult("log_type is only supported for logs, not %s.", act)
	}
	if args.Limit != 0 && !slices.Contains([]string{"activity_log", "logs", "log_file"}, act) {
		return jf.ErrResult("limit is only supported for activity_log, logs, or log_file, not %s.", act)
	}
	if strings.TrimSpace(args.Severity) != "" && act != "activity_log" && act != "log_file" {
		return jf.ErrResult("severity is only supported for activity_log or log_file, not %s.", act)
	}
	if strings.TrimSpace(args.MinDate) != "" && act != "activity_log" && act != "log_file" {
		return jf.ErrResult("min_date is only supported for activity_log or log_file, not %s.", act)
	}
	if strings.TrimSpace(args.MaxDate) != "" && act != "activity_log" && act != "log_file" {
		return jf.ErrResult("max_date is only supported for activity_log or log_file, not %s.", act)
	}
	if strings.TrimSpace(args.Contains) != "" && act != "activity_log" && act != "log_file" {
		return jf.ErrResult("contains is only supported for activity_log or log_file, not %s.", act)
	}
	if args.StartIndex != nil && act != "activity_log" {
		return jf.ErrResult("start_index is only supported for activity_log, not %s.", act)
	}
	if args.HasUserID != nil && act != "activity_log" {
		return jf.ErrResult("has_user_id is only supported for activity_log, not %s.", act)
	}
	if args.Days != nil && act != "activity_log" {
		return jf.ErrResult("days is only supported for activity_log, not %s.", act)
	}
	if strings.TrimSpace(args.ItemID) != "" && act != "activity_log" {
		return jf.ErrResult("item_id is only supported for activity_log, not %s.", act)
	}
	if strings.TrimSpace(args.Type) != "" && act != "activity_log" {
		return jf.ErrResult("type is only supported for activity_log, not %s.", act)
	}
	if strings.TrimSpace(args.SortBy) != "" && act != "activity_log" {
		return jf.ErrResult("sort_by is only supported for activity_log, not %s.", act)
	}
	if strings.TrimSpace(args.SortOrder) != "" && act != "activity_log" {
		return jf.ErrResult("sort_order is only supported for activity_log, not %s.", act)
	}
	return nil
}

func buildWhoamiPermissions(policy map[string]any) *jf.WhoamiPermissions {
	return &jf.WhoamiPermissions{
		EnableRemoteAccess:               jf.GetBool(policy, "EnableRemoteAccess"),
		EnableContentDeletion:            jf.GetBool(policy, "EnableContentDeletion"),
		EnableContentDownloading:         jf.GetBool(policy, "EnableContentDownloading"),
		EnableMediaPlayback:              jf.GetBool(policy, "EnableMediaPlayback"),
		EnableAudioPlaybackTranscoding:   jf.GetBool(policy, "EnableAudioPlaybackTranscoding"),
		EnableVideoPlaybackTranscoding:   jf.GetBool(policy, "EnableVideoPlaybackTranscoding"),
		EnablePlaybackRemuxing:           jf.GetBool(policy, "EnablePlaybackRemuxing"),
		EnableLiveTvAccess:               jf.GetBool(policy, "EnableLiveTvAccess"),
		EnableLiveTvManagement:           jf.GetBool(policy, "EnableLiveTvManagement"),
		EnableCollectionManagement:       jf.GetBool(policy, "EnableCollectionManagement"),
		EnableSubtitleManagement:         jf.GetBool(policy, "EnableSubtitleManagement"),
		EnableLyricManagement:            jf.GetBool(policy, "EnableLyricManagement"),
		EnablePublicSharing:              jf.GetBool(policy, "EnablePublicSharing"),
		EnableRemoteControlOfOtherUsers:  jf.GetBool(policy, "EnableRemoteControlOfOtherUsers"),
		EnableSharedDeviceControl:        jf.GetBool(policy, "EnableSharedDeviceControl"),
		EnableContentDeletionFromFolders: jf.ToStringSlice(policy["EnableContentDeletionFromFolders"]),
		MaxActiveSessions:                jf.GetInt(policy, "MaxActiveSessions"),
		RemoteClientBitrateLimit:         jf.GetInt(policy, "RemoteClientBitrateLimit"),
		BlockedTags:                      jf.ToStringSlice(policy["BlockedTags"]),
	}
}

func parseActivitySeverities(raw string) ([]string, string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "all") {
		return nil, ""
	}
	var out []string
	add := func(levels ...string) {
		for _, lv := range levels {
			if !slices.Contains(out, lv) {
				out = append(out, lv)
			}
		}
	}
	for level := range strings.SplitSeq(trimmed, ",") {
		level = strings.TrimSpace(level)
		if level == "" {
			continue
		}
		switch strings.ToLower(level) {
		case "warn+error", "warning+error", "warnings+errors":
			add("Warning", "Error", "Critical")
			continue
		case "warn", "warnings":
			add("Warning")
			continue
		case "errors", "error+":
			add("Error", "Critical")
			continue
		}
		i := slices.IndexFunc(jf.ActivitySeverities, func(s string) bool { return strings.EqualFold(s, level) })
		if i < 0 {
			return nil, level
		}
		add(jf.ActivitySeverities[i])
	}
	return out, ""
}
