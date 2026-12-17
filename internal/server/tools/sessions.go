package tools

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

const defaultResumeItemTypes = "Movie,Episode,Video,MusicVideo,Audio,Book,AudioBook"

func registerSessionsTool(server *mcp.Server, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool) {
	if !enabled("jellyfin_sessions", AnnotReadOnly) {
		return
	}
	sessActions := MultiActionCatalogs["jellyfin_sessions"]
	sessSchema := jf.WithEnums[jf.SessionsInput](map[string][]any{
		"action": sessActions.AllEnum(),
	})
	jf.WithPropBounds(sessSchema, "limit", jf.Ptr(1.0), jf.Ptr(float64(jf.MaxLimitCap)))
	jf.WithPropBounds(sessSchema, "active_within_seconds", jf.Ptr(1.0), nil)
	mcp.AddTool(server, &mcp.Tool{
		Name:         "jellyfin_sessions",
		Title:        "Sessions",
		InputSchema:  sessSchema,
		OutputSchema: jf.SchemaFor[jf.SessionsOutput](),
		Description: "Lists live connected client sessions right now (list; disconnected sessions are not retained) or saved Continue Watching in-progress items (resume; use for 'in the middle of' or 'haven't finished' asks; sorted by last_played newest first; excludes unstarted Next Up episodes, so when asked what is next in shows and Next Up tools are absent, state that Next Up is unavailable on this connection). " +
			"Action list accepts user_id, active_within_seconds, and device_id (exact ID or device/client name, not username), returning playing/paused/connected status, series/episode or artist/album details, play_state (position, runtime, mute, app volume or null when unreported, repeat mode, seek support, active streams; reflects last-reported client state when idle), hardware/software transcode details, supported_commands, queue_length, and now_viewing. " +
			"Action resume accepts include_item_types (pass 'Movie' for unfinished movies; defaults to playable media types), parent_id (library name or ID), search_term (pass title to check where someone stopped), exclude_active_sessions (set true to omit items playing right now), user_id (omit for the connected user, pass a username/ID for one user, or pass 'all' as admin when asked about everyone in the household), and limit (1-500, default 25), returning progress, exact position, remaining_minutes, play_count, and last_played.",
		Annotations: AnnotReadOnly,
	}, func(ctx context.Context, req *mcp.CallToolRequest, args jf.SessionsInput) (*mcp.CallToolResult, *jf.SessionsOutput, error) {
		switch args.Action {
		case "list":
			return handleSessionsList(ctx, client, enabled, args)
		case "resume":
			return handleSessionsResume(ctx, client, enabled, args)
		default:
			return sessActions.InvalidActionErr(args.Action), nil, nil
		}
	})
}

func sessionStatusRank(s jf.SessionInfo) int {
	if s.NowPlaying == nil {
		return 2
	}
	if s.PlayState != nil && s.PlayState.IsPaused {
		return 1
	}
	return 0
}

func checkSupportedCommand(session map[string]any, accepted ...string) *mcp.CallToolResult {
	supported, present := extractSupportedCommands(session)
	if !present {
		return nil
	}
	for _, want := range accepted {
		for _, got := range supported {
			if strings.EqualFold(got, want) {
				return nil
			}
		}
	}
	supportedList := "none"
	if len(supported) > 0 {
		supportedList = strings.Join(supported, ", ")
	}
	return jf.ErrResult("Session '%s' (%s) does not support '%s' (supported commands: %s).",
		jf.GetString(session, "DeviceName"), jf.GetString(session, "Client"), accepted[0], supportedList)
}

func extractSupportedCommands(session map[string]any) ([]string, bool) {
	present := false
	var out []string
	addSlice := func(raw any) {
		for _, v := range jf.ToStringSlice(raw) {
			trimmed := strings.TrimSpace(v)
			if trimmed != "" && !slices.Contains(out, trimmed) {
				out = append(out, trimmed)
			}
		}
	}
	if caps := jf.ToMap(session["Capabilities"]); caps != nil {
		if raw, ok := caps["SupportedCommands"]; ok && raw != nil {
			present = true
			addSlice(raw)
		}
	}
	if raw, ok := session["SupportedCommands"]; ok && raw != nil {
		present = true
		addSlice(raw)
	}
	return out, present
}

func sessionTargetLabel(session map[string]any) string {
	dev := strings.TrimSpace(jf.GetString(session, "DeviceName"))
	if dev == "" {
		dev = jf.GetString(session, "Id")
	}
	user := strings.TrimSpace(jf.GetString(session, "UserName"))
	if user != "" {
		return fmt.Sprintf("'%s' (user: %s)", dev, user)
	}
	return fmt.Sprintf("'%s'", dev)
}

func sessionInterruptedSummary(session map[string]any) string {
	np := jf.ToMap(session["NowPlayingItem"])
	if np == nil {
		return ""
	}
	name := jf.GetString(np, "Name")
	if series := jf.GetString(np, "SeriesName"); series != "" {
		sNum := jf.GetInt(np, "ParentIndexNumber")
		eNum := jf.GetInt(np, "IndexNumber")
		if sNum > 0 && eNum > 0 {
			name = fmt.Sprintf("%s S%02dE%02d '%s'", series, sNum, eNum, name)
		} else {
			name = fmt.Sprintf("%s - %s", series, name)
		}
	} else {
		name = fmt.Sprintf("'%s'", name)
	}
	ps := jf.ToMap(session["PlayState"])
	if ps != nil {
		pos := jf.GetInt64(ps, "PositionTicks")
		state := "playing"
		if jf.GetBool(ps, "IsPaused") {
			state = "paused"
		}
		if pos > 0 {
			return fmt.Sprintf("%s (%s at %s)", name, state, jf.FormatClockTicks(pos))
		}
		return fmt.Sprintf("%s (%s)", name, state)
	}
	return name
}

func extractPriorAudioState(session map[string]any) (*int, *bool) {
	ps := jf.ToMap(session["PlayState"])
	if ps == nil {
		return nil, nil
	}
	prevVol := jf.GetIntPtr(ps, "VolumeLevel")
	var prevMuted *bool
	if rawMuted, ok := ps["IsMuted"]; ok && rawMuted != nil {
		prevMuted = jf.BoolPtr(jf.GetBool(ps, "IsMuted"))
	}
	return prevVol, prevMuted
}

// controllableSession resolves sessionID (by exact session ID or unambiguous
// DeviceName) and returns the matched session map, or an error result when no
// active session matches or when the target client does not accept remote control.
func controllableSession(ctx context.Context, client jf.Client, sessionID string) (string, map[string]any, *mcp.CallToolResult) {
	trimmed := strings.TrimSpace(sessionID)
	if trimmed == "" {
		return "", nil, jf.ErrResult("session_id is required. Use jellyfin_sessions list to find active sessions.")
	}
	var sessions []map[string]any
	if err := client.Get(ctx, "/Sessions", nil, &sessions); err != nil {
		return "", nil, jf.ErrResult("Jellyfin API error: %v", err)
	}
	normTarget := jf.NormalizeID(trimmed)
	for _, s := range sessions {
		id := jf.GetString(s, "Id")
		if id == "" || (id != trimmed && jf.NormalizeID(id) != normTarget) {
			continue
		}
		if !jf.SessionSupportsControl(s) {
			return "", nil, jf.ErrResult("Session '%s' (%s) does not accept remote control, so nothing was sent. Use jellyfin_sessions list and pick a session whose supports_media_control is true.", jf.GetString(s, "DeviceName"), jf.GetString(s, "Client"))
		}
		return jf.SanitizeID(id), s, nil
	}

	var exact, fold []map[string]any
	var controllableDevices []string
	for _, s := range sessions {
		id := jf.GetString(s, "Id")
		dev := jf.GetString(s, "DeviceName")
		if id == "" || dev == "" {
			continue
		}
		if jf.SessionSupportsControl(s) && !slices.Contains(controllableDevices, dev) {
			controllableDevices = append(controllableDevices, dev)
		}
		if dev == trimmed {
			exact = append(exact, s)
		}
		if strings.EqualFold(dev, trimmed) {
			fold = append(fold, s)
		}
	}
	matches := exact
	if len(matches) == 0 {
		matches = fold
	}
	if len(matches) == 1 {
		s := matches[0]
		if !jf.SessionSupportsControl(s) {
			return "", nil, jf.ErrResult("Session '%s' (%s) does not accept remote control, so nothing was sent. Use jellyfin_sessions list and pick a session whose supports_media_control is true.", jf.GetString(s, "DeviceName"), jf.GetString(s, "Client"))
		}
		return jf.SanitizeID(jf.GetString(s, "Id")), s, nil
	}
	if len(matches) > 1 {
		var ctrl []map[string]any
		for _, s := range matches {
			if jf.SessionSupportsControl(s) {
				ctrl = append(ctrl, s)
			}
		}
		if len(ctrl) == 0 {
			if len(controllableDevices) > 0 {
				return "", nil, jf.ErrResult("None of the %d sessions on device '%s' accept remote control, so nothing was sent (controllable devices: %s). Use jellyfin_sessions list and pick a session whose supports_media_control is true.", len(matches), trimmed, strings.Join(controllableDevices, ", "))
			}
			return "", nil, jf.ErrResult("None of the %d sessions on device '%s' accept remote control, so nothing was sent. Use jellyfin_sessions list and pick a session whose supports_media_control is true.", len(matches), trimmed)
		}
		if len(ctrl) == 1 {
			return jf.SanitizeID(jf.GetString(ctrl[0], "Id")), ctrl[0], nil
		}
		candidates := make([]string, 0, len(ctrl))
		for _, c := range ctrl {
			cid := jf.GetString(c, "Id")
			user := jf.GetString(c, "UserName")
			if user == "" {
				user = "unknown user"
			}
			cl := jf.GetString(c, "Client")
			state := "idle"
			if intr := sessionInterruptedSummary(c); intr != "" {
				state = intr
			}
			candidates = append(candidates, fmt.Sprintf("%s (user: %s, client: %s, %s)", cid, user, cl, state))
		}
		return "", nil, jf.ErrResult("Multiple controllable sessions match device '%s': %s. Pass the exact session_id.", trimmed, strings.Join(candidates, "; "))
	}

	if len(controllableDevices) > 0 {
		return "", nil, jf.ErrResult("No active session matches ID or device name '%s' (controllable devices: %s). Use jellyfin_sessions list to find active sessions.", trimmed, strings.Join(controllableDevices, ", "))
	}
	return "", nil, jf.ErrResult("No active session matches ID or device name '%s'. Use jellyfin_sessions list to find active sessions.", trimmed)
}

func sessionListSummaryNotes(infos []jf.SessionInfo) []string {
	if len(infos) == 0 {
		return nil
	}
	var playing, paused, idle int
	for _, s := range infos {
		switch {
		case s.NowPlaying == nil:
			idle++
		case s.PlayState != nil && s.PlayState.IsPaused:
			paused++
		default:
			playing++
		}
	}
	if playing == 0 && paused == 0 {
		return []string{fmt.Sprintf("No sessions are playing media right now (%d connected and idle).", idle)}
	}
	var parts []string
	if playing > 0 {
		parts = append(parts, fmt.Sprintf("%d playing", playing))
	}
	if paused > 0 {
		parts = append(parts, fmt.Sprintf("%d paused", paused))
	}
	if idle > 0 {
		parts = append(parts, fmt.Sprintf("%d connected and idle", idle))
	}
	return []string{fmt.Sprintf("Session summary: %s.", strings.Join(parts, ", "))}
}

func sessionMatchesUser(s map[string]any, normUID, rawTarget, resolvedName string) bool {
	if normUID != "" && jf.NormalizeID(jf.GetString(s, "UserId")) == normUID {
		return true
	}
	uName := jf.GetString(s, "UserName")
	if strings.EqualFold(uName, rawTarget) || (resolvedName != "" && strings.EqualFold(uName, resolvedName)) {
		return true
	}
	for _, au := range jf.ToSlice(s["AdditionalUsers"]) {
		aum := jf.ToMap(au)
		if normUID != "" && jf.NormalizeID(jf.GetString(aum, "UserId")) == normUID {
			return true
		}
		auName := jf.GetString(aum, "UserName")
		if strings.EqualFold(auName, rawTarget) || (resolvedName != "" && strings.EqualFold(auName, resolvedName)) {
			return true
		}
	}
	return false
}

func handleSessionsList(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, args jf.SessionsInput) (*mcp.CallToolResult, *jf.SessionsOutput, error) {
	var stray []string
	if args.Limit != 0 {
		stray = append(stray, "limit")
	}
	if strings.TrimSpace(args.IncludeItemTypes) != "" {
		stray = append(stray, "include_item_types")
	}
	if strings.TrimSpace(args.ParentID) != "" {
		stray = append(stray, "parent_id")
	}
	if strings.TrimSpace(args.SearchTerm) != "" {
		stray = append(stray, "search_term")
	}
	if args.ExcludeActiveSessions != nil {
		stray = append(stray, "exclude_active_sessions")
	}
	if len(stray) > 0 {
		return jf.ErrResult("Parameter(s) %s apply only to action='resume', not action='list'.", strings.Join(stray, ", ")), nil, nil
	}
	if args.ActiveWithinSeconds != nil && *args.ActiveWithinSeconds <= 0 {
		return jf.ErrResult("active_within_seconds must be a positive number of seconds (got %d).", *args.ActiveWithinSeconds), nil, nil
	}

	rawUserArg := strings.TrimSpace(args.UserID)
	explicitAll := strings.EqualFold(rawUserArg, "all")
	targetUser := rawUserArg
	if explicitAll {
		targetUser = ""
	}
	var resolvedUID, resolvedName string
	if targetUser != "" {
		uid, uname, err := jf.ResolveUserWithName(ctx, client, targetUser)
		if err != nil {
			res := resolveUserErrResult(err, enabled)
			if len(res.Content) > 0 {
				if tc, ok := res.Content[0].(*mcp.TextContent); ok && tc != nil {
					tc.Text += " On action='list', omit user_id to list all currently connected sessions."
				}
			}
			return res, nil, nil
		}
		resolvedUID = uid
		resolvedName = uname
	}

	var sessParams url.Values
	if args.ActiveWithinSeconds != nil {
		sessParams = url.Values{
			"activeWithinSeconds": {strconv.Itoa(*args.ActiveWithinSeconds)},
		}
	}

	var sessions []map[string]any
	if err := client.Get(ctx, "/Sessions", sessParams, &sessions); err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}

	nonAdminOwnScope := false
	if targetUser == "" {
		var probeUsers []map[string]any
		if uErr := client.Get(ctx, "/Users", nil, &probeUsers); jf.HasHTTPStatus(uErr, http.StatusForbidden) {
			nonAdminOwnScope = true
		}
	}

	var allConnectedDevices []string
	var matchedUserByDevice string
	if devFilter := strings.TrimSpace(args.DeviceID); devFilter != "" {
		lowerDev := strings.ToLower(devFilter)
		filtered := make([]map[string]any, 0, len(sessions))
		for _, s := range sessions {
			dName := strings.TrimSpace(jf.GetString(s, "DeviceName"))
			cName := strings.TrimSpace(jf.GetString(s, "Client"))
			dID := strings.TrimSpace(jf.GetString(s, "DeviceId"))
			uName := strings.TrimSpace(jf.GetString(s, "UserName"))
			devLabel := dName
			if devLabel == "" {
				devLabel = cName
			}
			if devLabel != "" && !slices.Contains(allConnectedDevices, devLabel) {
				allConnectedDevices = append(allConnectedDevices, devLabel)
			}
			if matchedUserByDevice == "" && uName != "" && strings.EqualFold(uName, devFilter) {
				matchedUserByDevice = uName
			}
			if strings.EqualFold(dID, devFilter) ||
				strings.Contains(strings.ToLower(dName), lowerDev) ||
				strings.Contains(strings.ToLower(cName), lowerDev) ||
				strings.Contains(strings.ToLower(dName+" "+cName), lowerDev) {
				filtered = append(filtered, s)
			}
		}
		sessions = filtered
	}

	if targetUser != "" {
		normUID := jf.NormalizeID(resolvedUID)
		filtered := make([]map[string]any, 0, len(sessions))
		for _, s := range sessions {
			if sessionMatchesUser(s, normUID, targetUser, resolvedName) {
				filtered = append(filtered, s)
			}
		}
		sessions = filtered
	}

	infos := jf.SessionsFrom(sessions)
	slices.SortStableFunc(infos, func(a, b jf.SessionInfo) int {
		return sessionStatusRank(a) - sessionStatusRank(b)
	})

	notes := sessionListSummaryNotes(infos)
	var playingCount, pausedCount, idleCount int
	for _, inf := range infos {
		switch inf.Status {
		case "playing":
			playingCount++
		case "paused":
			pausedCount++
		default:
			idleCount++
		}
	}

	var scopeParts []string
	if args.ActiveWithinSeconds != nil {
		scopeParts = append(scopeParts, fmt.Sprintf("currently connected sessions active within last %ds (disconnected sessions are not retained by Jellyfin)", *args.ActiveWithinSeconds))
		notes = append(notes, fmt.Sprintf("Filtered by active_within_seconds=%d (%d playing, %d paused, %d connected and idle; disconnected sessions are not retained by Jellyfin, so past sessions that closed within this window do not appear here).", *args.ActiveWithinSeconds, playingCount, pausedCount, idleCount))
	} else {
		scopeParts = append(scopeParts, "all currently held client sessions (disconnected sessions are not retained)")
	}
	if devID := strings.TrimSpace(args.DeviceID); devID != "" {
		scopeParts = append(scopeParts, fmt.Sprintf("device filter=%q", devID))
		if len(infos) == 0 {
			userHint := ""
			if matchedUserByDevice != "" {
				userHint = fmt.Sprintf("; device_id filters client/device names rather than usernames, so pass user_id=%q to filter by user", matchedUserByDevice)
			}
			if len(allConnectedDevices) > 0 {
				notes = append(notes, fmt.Sprintf("No connected session matched device %q (currently connected devices: %s%s).", devID, strings.Join(allConnectedDevices, ", "), userHint))
			} else {
				notes = append(notes, fmt.Sprintf("No connected session matched device %q (0 client sessions are currently connected%s).", devID, userHint))
			}
		}
	}
	if explicitAll {
		notes = append(notes, "action='list' shows live connected client sessions only; for saved in-progress ('in the middle of' / Continue Watching) items across all household users, call action='resume' with user_id='all'.")
	}
	userOut := ""
	if targetUser != "" {
		label := targetUser
		if resolvedName != "" && !strings.EqualFold(resolvedName, targetUser) {
			label = fmt.Sprintf("%s (%s)", resolvedName, resolvedUID)
		} else if resolvedName != "" {
			label = resolvedName
		}
		userOut = label
		scopeParts = append(scopeParts, fmt.Sprintf("user='%s' (including AdditionalUsers)", label))
		if len(infos) == 0 {
			notes = append(notes, fmt.Sprintf("No active or connected client sessions for user '%s'.", label))
		}
	} else if nonAdminOwnScope {
		scopeParts = append(scopeParts, "connected account's own sessions only (non-administrator token)")
		notes = append(notes, "Non-administrator token: Jellyfin returns only sessions belonging to the connected account, not other household users.")
	} else {
		scopeParts = append(scopeParts, "all household users")
	}
	scopeParts = append(scopeParts, fmt.Sprintf("%d playing, %d paused, %d connected and idle", playingCount, pausedCount, idleCount))

	shown := len(infos)
	return nil, &jf.SessionsOutput{
		ActionScope: strings.Join(scopeParts, "; "),
		User:        userOut,
		TotalCount:  &shown,
		Shown:       &shown,
		Sessions:    &infos,
		Notes:       notes,
	}, nil
}

func normalizeResumeItemTypes(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	var out []string
	for _, part := range strings.Split(trimmed, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		switch strings.ToLower(p) {
		case "movie", "movies":
			out = append(out, "Movie")
		case "episode", "episodes":
			out = append(out, "Episode")
		case "audio", "song", "track":
			out = append(out, "Audio")
		case "video":
			out = append(out, "Video")
		case "musicvideo":
			out = append(out, "MusicVideo")
		case "book":
			out = append(out, "Book")
		case "audiobook":
			out = append(out, "AudioBook")
		case "series", "show", "tv":
			return "", fmt.Errorf("include_item_types=%q is a container type; pass 'Episode' for TV episodes in progress or 'Movie' for movies", p)
		default:
			return "", fmt.Errorf("invalid include_item_types value %q; valid resumable types: Movie, Episode, Audio, Video, MusicVideo, Book, AudioBook", p)
		}
	}
	if len(out) == 0 {
		return "", fmt.Errorf("include_item_types has no item types: %q", raw)
	}
	return strings.Join(out, ","), nil
}

func buildResumeMediaItem(m map[string]any, ownerName string) (jf.MediaItem, string) {
	it := jf.MediaItemFrom(m)
	it.Overview = ""
	rawLP := jf.LastPlayedOf(m)
	if rawLP != "" {
		it.LastPlayed = jf.LocalDateTime(rawLP)
	}
	if ud := jf.ToMap(m["UserData"]); ud != nil {
		if _, hasPC := ud["PlayCount"]; hasPC && ud["PlayCount"] != nil {
			pc := jf.GetInt(ud, "PlayCount")
			it.PlayCount = &pc
		}
		if posTicks := jf.GetInt64(ud, "PlaybackPositionTicks"); posTicks > 0 {
			posSec := posTicks / jf.TicksPerSecond
			it.PositionSeconds = &posSec
			it.Position = jf.FormatClockTicks(posTicks)
			if rtTicks := jf.GetInt64(m, "RunTimeTicks"); rtTicks > posTicks {
				remMin := (rtTicks - posTicks) / jf.TicksPerMinute
				it.RemainingMinutes = &remMin
			}
		}
	}
	if ownerName != "" {
		it.User = ownerName
	}
	return it, rawLP
}

func resolveResumeParentID(ctx context.Context, client jf.Client, userID, rawParent string) (string, string, *mcp.CallToolResult) {
	trimmed := strings.TrimSpace(rawParent)
	if trimmed == "" {
		return "", "", nil
	}
	id, name, err := resolveLibraryOrParent(ctx, client, userID, trimmed)
	if err != nil {
		return "", "", jf.ResolveErrResult(err)
	}
	if id == "" {
		return "", "", jf.ErrResult("Invalid parent_id %q.", rawParent)
	}
	if name == "" {
		if jf.IsJellyfinID(trimmed) {
			name = id
		} else {
			name = trimmed
		}
	}
	return id, name, nil
}

func handleSessionsResume(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, args jf.SessionsInput) (*mcp.CallToolResult, *jf.SessionsOutput, error) {
	if args.ActiveWithinSeconds != nil || strings.TrimSpace(args.DeviceID) != "" {
		return jf.ErrResult("active_within_seconds and device_id apply only to action='list', not action='resume'."), nil, nil
	}
	if args.Limit < 0 {
		return jf.ErrResult("limit must be between 1 and %d (got %d).", jf.MaxLimitCap, args.Limit), nil, nil
	}
	itemTypes, err := normalizeResumeItemTypes(args.IncludeItemTypes)
	if err != nil {
		return jf.ErrResult("%v.", err), nil, nil
	}
	searchTerm := strings.TrimSpace(args.SearchTerm)
	maxItems := jf.ClampInt(args.Limit, 25, jf.MaxLimitCap)

	// Household-wide resume when user_id='all'.
	if strings.EqualFold(strings.TrimSpace(args.UserID), "all") {
		return handleHouseholdResume(ctx, client, enabled, args, itemTypes, searchTerm, maxItems)
	}

	var userID, userLabel string
	if strings.TrimSpace(args.UserID) == "" {
		uid, uErr := client.GetUserID(ctx)
		if uErr != nil {
			return resolveUserErrResult(uErr, enabled), nil, nil
		}
		userID = uid
		userLabel = strings.TrimSpace(jf.CallerUserName(client, uid))
	} else {
		uid, uname, uErr := jf.EffectiveUserWithName(ctx, client, args.UserID)
		if uErr != nil {
			return resolveUserErrResult(uErr, enabled), nil, nil
		}
		userID = uid
		userLabel = strings.TrimSpace(uname)
	}
	if userLabel == "" {
		userLabel = userID
	}

	parentID, parentLabel, parentErr := resolveResumeParentID(ctx, client, userID, args.ParentID)
	if parentErr != nil {
		return parentErr, nil, nil
	}

	// /UserItems/Resume lists Continue Watching items ordered by LastPlayedDate
	// descending. Unless ExcludeActiveSessions=true is passed, Jellyfin includes
	// items currently playing in an active session as well.
	effectiveItemTypes := itemTypes
	if effectiveItemTypes == "" {
		effectiveItemTypes = defaultResumeItemTypes
	}
	params := url.Values{
		"UserId":           {userID},
		"EnableImages":     {"false"},
		"EnableUserData":   {"true"},
		"IncludeItemTypes": {effectiveItemTypes},
	}
	if parentID != "" {
		params.Set("ParentId", parentID)
	}
	if searchTerm != "" {
		params.Set("SearchTerm", searchTerm)
	}
	if args.ExcludeActiveSessions != nil {
		params.Set("ExcludeActiveSessions", strconv.FormatBool(*args.ExcludeActiveSessions))
	}

	rawItems, total, err := jf.FetchAllPages(ctx, client, "/UserItems/Resume", params, maxItems)
	if err != nil {
		if jf.HasHTTPStatus(err, http.StatusForbidden) {
			return jf.ErrResult("This Jellyfin token does not have permission to read Continue Watching items for user '%s' (HTTP 403). Omit user_id to read the connected account's own list.", userLabel), nil, nil
		}
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	items := make([]jf.MediaItem, 0, len(rawItems))
	for _, raw := range rawItems {
		m := jf.ToMap(raw)
		if m == nil {
			continue
		}
		it, _ := buildResumeMediaItem(m, "")
		items = append(items, it)
	}

	notes := moreNote(len(items), total, maxItems, "")
	if args.Limit > jf.MaxLimitCap {
		notes = append(notes, fmt.Sprintf("limit was clamped from %d to %d.", args.Limit, jf.MaxLimitCap))
	}
	if searchTerm != "" && len(items) == 0 && enabled != nil && enabled("jellyfin_playback_stats", AnnotReadOnly) {
		notes = append(notes, fmt.Sprintf("No in-progress resume entry matched %q for '%s'; call jellyfin_playback_stats action='played_status' with item_id=%q to check whether it was already finished or has not been started.", searchTerm, userLabel, searchTerm))
	}
	if enabled != nil && !enabled("jellyfin_tv_shows", AnnotReadOnly) && !enabled("jellyfin_recommendations", AnnotReadOnly) {
		notes = append(notes, "Resume lists started in-progress items only; unstarted Next Up episodes are not available on this connection (find-media tools are not loaded).")
	}

	activeClause := "includes items playing now unless exclude_active_sessions=true"
	if args.ExcludeActiveSessions != nil && *args.ExcludeActiveSessions {
		activeClause = "excludes items playing in active sessions"
	}
	var filterParts []string
	if parentLabel != "" {
		filterParts = append(filterParts, fmt.Sprintf("library='%s'", parentLabel))
	}
	if itemTypes != "" {
		filterParts = append(filterParts, fmt.Sprintf("include_item_types=%s", itemTypes))
	}
	if searchTerm != "" {
		filterParts = append(filterParts, fmt.Sprintf("search_term=%q", searchTerm))
	}
	filterStr := ""
	if len(filterParts) > 0 {
		filterStr = "; " + strings.Join(filterParts, ", ")
	}
	shown := len(items)
	scope := fmt.Sprintf("Continue Watching for user '%s'%s (sorted by last_played newest first; showing %d of %d; in-progress items only, excludes unstarted Next Up episodes; %s)", userLabel, filterStr, shown, total, activeClause)
	return nil, &jf.SessionsOutput{
		ActionScope: scope,
		User:        userLabel,
		TotalCount:  &total,
		Shown:       &shown,
		Resume:      &items,
		Notes:       notes,
	}, nil
}

func handleHouseholdResume(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, args jf.SessionsInput, itemTypes, searchTerm string, maxItems int) (*mcp.CallToolResult, *jf.SessionsOutput, error) {
	var users []map[string]any
	if err := client.Get(ctx, "/Users", nil, &users); err != nil {
		if jf.HasHTTPStatus(err, http.StatusForbidden) {
			return jf.ErrResult("user_id='all' requires an administrator token to list household users (HTTP 403). Omit user_id to read the connected account's own Continue Watching list."), nil, nil
		}
		return jf.ErrResult("Jellyfin API error listing users: %v", err), nil, nil
	}
	parentID, parentLabel, parentErr := resolveResumeParentID(ctx, client, "", args.ParentID)
	if parentErr != nil {
		return parentErr, nil, nil
	}

	type scoredResume struct {
		item  jf.MediaItem
		rawLP string
	}
	type userResumeBucket struct {
		name  string
		total int
		items []scoredResume
	}

	effectiveItemTypes := itemTypes
	if effectiveItemTypes == "" {
		effectiveItemTypes = defaultResumeItemTypes
	}

	var buckets []userResumeBucket
	var checkedUsers []string
	var emptyUsers []string
	var unreadUsers []string
	var userCountParts []string
	total := 0

	for _, u := range users {
		if jf.GetBool(jf.ToMap(u["Policy"]), "IsDisabled") {
			continue
		}
		uid := strings.TrimSpace(jf.GetString(u, "Id"))
		uName := strings.TrimSpace(jf.GetString(u, "Name"))
		if uid == "" {
			continue
		}
		if uName == "" {
			uName = uid
		}
		params := url.Values{
			"UserId":           {uid},
			"EnableImages":     {"false"},
			"EnableUserData":   {"true"},
			"IncludeItemTypes": {effectiveItemTypes},
		}
		if parentID != "" {
			params.Set("ParentId", parentID)
		}
		if searchTerm != "" {
			params.Set("SearchTerm", searchTerm)
		}
		if args.ExcludeActiveSessions != nil {
			params.Set("ExcludeActiveSessions", strconv.FormatBool(*args.ExcludeActiveSessions))
		}
		rawItems, uTotal, err := jf.FetchAllPages(ctx, client, "/UserItems/Resume", params, maxItems)
		if err != nil {
			unreadUsers = append(unreadUsers, uName)
			continue
		}
		checkedUsers = append(checkedUsers, uName)
		uItems := make([]scoredResume, 0, len(rawItems))
		for _, raw := range rawItems {
			m := jf.ToMap(raw)
			if m == nil {
				continue
			}
			it, rawLP := buildResumeMediaItem(m, uName)
			uItems = append(uItems, scoredResume{item: it, rawLP: rawLP})
		}
		if len(uItems) == 0 {
			emptyUsers = append(emptyUsers, uName)
			continue
		}
		slices.SortStableFunc(uItems, func(a, b scoredResume) int {
			return strings.Compare(b.rawLP, a.rawLP)
		})
		if uTotal < len(uItems) {
			uTotal = len(uItems)
		}
		total += uTotal
		userCountParts = append(userCountParts, fmt.Sprintf("%s: %d", uName, uTotal))
		buckets = append(buckets, userResumeBucket{name: uName, total: uTotal, items: uItems})
	}

	// Sort active user buckets by each user's newest item so small limits still pick the newest active users first.
	slices.SortStableFunc(buckets, func(a, b userResumeBucket) int {
		return strings.Compare(b.items[0].rawLP, a.items[0].rawLP)
	})

	var combined []scoredResume
	totalFetched := 0
	for _, b := range buckets {
		totalFetched += len(b.items)
	}
	if totalFetched <= maxItems || len(buckets) <= 1 {
		for _, b := range buckets {
			combined = append(combined, b.items...)
		}
		slices.SortStableFunc(combined, func(a, b scoredResume) int {
			return strings.Compare(b.rawLP, a.rawLP)
		})
		if len(combined) > maxItems {
			combined = combined[:maxItems]
		}
	} else {
		// Fair per-user quota prevents one prolific user from starving other household users when limit < total.
		quota := max(1, maxItems/len(buckets))
		var overflow []scoredResume
		for _, b := range buckets {
			take := min(quota, len(b.items))
			if len(combined)+take > maxItems {
				take = maxItems - len(combined)
			}
			if take > 0 {
				combined = append(combined, b.items[:take]...)
			}
			if take < len(b.items) {
				overflow = append(overflow, b.items[take:]...)
			}
		}
		if rem := maxItems - len(combined); rem > 0 && len(overflow) > 0 {
			slices.SortStableFunc(overflow, func(a, b scoredResume) int {
				return strings.Compare(b.rawLP, a.rawLP)
			})
			combined = append(combined, overflow[:min(rem, len(overflow))]...)
		}
		slices.SortStableFunc(combined, func(a, b scoredResume) int {
			return strings.Compare(b.rawLP, a.rawLP)
		})
	}

	items := make([]jf.MediaItem, len(combined))
	for i, c := range combined {
		items[i] = c.item
	}

	notes := moreNote(len(items), total, maxItems, "")
	if len(userCountParts) > 0 {
		notes = append(notes, fmt.Sprintf("Per-user in-progress totals: %s.", strings.Join(userCountParts, ", ")))
	}
	if len(emptyUsers) > 0 {
		notes = append(notes, fmt.Sprintf("Users with 0 matching in-progress items: %s.", strings.Join(emptyUsers, ", ")))
	}
	if len(unreadUsers) > 0 {
		notes = append(notes, fmt.Sprintf("Could not read Continue Watching for: %s.", strings.Join(unreadUsers, ", ")))
	}
	if searchTerm != "" && len(items) == 0 && enabled != nil && enabled("jellyfin_playback_stats", AnnotReadOnly) {
		notes = append(notes, fmt.Sprintf("No household user currently has %q in progress; call jellyfin_playback_stats action='played_status' with item_id=%q to check completed and unstarted watch state across users.", searchTerm, searchTerm))
	}
	var filterParts []string
	if parentLabel != "" {
		filterParts = append(filterParts, fmt.Sprintf("library='%s'", parentLabel))
	}
	if itemTypes != "" {
		filterParts = append(filterParts, fmt.Sprintf("include_item_types=%s", itemTypes))
	}
	if searchTerm != "" {
		filterParts = append(filterParts, fmt.Sprintf("search_term=%q", searchTerm))
	}
	filterStr := ""
	if len(filterParts) > 0 {
		filterStr = "; " + strings.Join(filterParts, ", ")
	}
	shown := len(items)
	scope := fmt.Sprintf("Household Continue Watching across %d enabled %s (%s)%s (sorted by last_played newest first; showing %d of %d; in-progress items only, excludes unstarted Next Up episodes)", len(checkedUsers), plural(len(checkedUsers), "user", "users"), strings.Join(checkedUsers, ", "), filterStr, shown, total)
	return nil, &jf.SessionsOutput{
		ActionScope: scope,
		User:        "all",
		TotalCount:  &total,
		Shown:       &shown,
		Resume:      &items,
		Notes:       notes,
	}, nil
}
