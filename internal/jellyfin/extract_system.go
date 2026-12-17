package jellyfin

import (
	"fmt"
	"math"
	"strings"
)

// SessionSupportsControl reports whether a raw Jellyfin session accepts remote
// playback and UI commands, honoring top-level SupportsRemoteControl and
// SupportsMediaControl first, then Capabilities.SupportsMediaControl.
func SessionSupportsControl(s map[string]any) bool {
	if raw, ok := s["SupportsRemoteControl"]; ok && raw != nil {
		if b, isBool := raw.(bool); isBool && !b {
			return false
		}
	}
	if rawTopMC, ok := s["SupportsMediaControl"]; ok && rawTopMC != nil {
		if b, isBool := rawTopMC.(bool); isBool {
			return b
		}
	}
	if rawRC, ok := s["SupportsRemoteControl"]; ok && rawRC != nil {
		if b, isBool := rawRC.(bool); isBool {
			caps := ToMap(s["Capabilities"])
			if caps == nil {
				return b
			}
			if rawMC, hasMC := caps["SupportsMediaControl"]; hasMC && rawMC != nil {
				return GetBool(caps, "SupportsMediaControl") || b
			}
			return b
		}
	}
	return GetBool(ToMap(s["Capabilities"]), "SupportsMediaControl")
}

func extractSessionSupportedCommands(s map[string]any) []string {
	var out []string
	seen := map[string]bool{}
	add := func(raw any) {
		for _, v := range ToStringSlice(raw) {
			trimmed := strings.TrimSpace(v)
			if trimmed != "" && !seen[trimmed] {
				seen[trimmed] = true
				out = append(out, trimmed)
			}
		}
	}
	if caps := ToMap(s["Capabilities"]); caps != nil {
		add(caps["SupportedCommands"])
	}
	add(s["SupportedCommands"])
	return out
}

// SessionFrom is a raw Jellyfin session with its status: playing or paused
// when an item is loaded, otherwise connected (idle).
func SessionFrom(s map[string]any) SessionInfo {
	session := SessionInfo{
		SessionID:         GetString(s, "Id"),
		User:              GetString(s, "UserName"),
		Client:            GetString(s, "Client"),
		AppVersion:        GetString(s, "ApplicationVersion"),
		DeviceName:        GetString(s, "DeviceName"),
		DeviceID:          GetString(s, "DeviceId"),
		DeviceType:        GetString(s, "DeviceType"),
		RemoteIP:          GetString(s, "RemoteEndPoint"),
		LastActivity:      LocalDateTime(GetString(s, "LastActivityDate")),
		Status:            "connected",
		SupportedCommands: extractSessionSupportedCommands(s),

		SupportsMediaControl: SessionSupportsControl(s),
	}
	if rawActive, ok := s["IsActive"]; ok && rawActive != nil {
		if b, isBool := rawActive.(bool); isBool {
			session.IsActive = BoolPtr(b)
		}
	}
	if rawRC, ok := s["SupportsRemoteControl"]; ok && rawRC != nil {
		if b, isBool := rawRC.(bool); isBool {
			session.SupportsRemoteControl = BoolPtr(b)
		}
	}
	for _, au := range ToSlice(s["AdditionalUsers"]) {
		aum := ToMap(au)
		if label := strings.TrimSpace(GetString(aum, "UserName")); label != "" {
			session.AdditionalUsers = append(session.AdditionalUsers, label)
		} else if uid := strings.TrimSpace(GetString(aum, "UserId")); uid != "" {
			session.AdditionalUsers = append(session.AdditionalUsers, uid)
		}
	}
	if nv := ToMap(s["NowViewingItem"]); nv != nil {
		nvID := GetString(nv, "Id")
		nvName := GetString(nv, "Name")
		if nvID != "" || nvName != "" {
			session.NowViewing = &NowViewingInfo{
				ID:         nvID,
				Name:       nvName,
				Type:       GetString(nv, "Type"),
				SeriesName: GetString(nv, "SeriesName"),
			}
		}
	}
	if rawQueue, hasQueue := s["NowPlayingQueue"]; hasQueue && rawQueue != nil {
		qSlice := ToSlice(rawQueue)
		qLen := len(qSlice)
		session.QueueLength = &qLen
		for i := 0; i < len(qSlice) && i < 10; i++ {
			if qid := strings.TrimSpace(GetString(ToMap(qSlice[i]), "Id")); qid != "" {
				session.QueueItemIDs = append(session.QueueItemIDs, qid)
			}
		}
	}
	np := ToMap(s["NowPlayingItem"])
	if ps := ToMap(s["PlayState"]); ps != nil {
		playState := &PlayStateInfo{
			IsPaused:            GetBool(ps, "IsPaused"),
			IsMuted:             GetBool(ps, "IsMuted"),
			CanSeek:             GetBool(ps, "CanSeek"),
			Volume:              GetIntPtr(ps, "VolumeLevel"),
			AudioStreamIndex:    GetIntPtr(ps, "AudioStreamIndex"),
			SubtitleStreamIndex: GetIntPtr(ps, "SubtitleStreamIndex"),
			RepeatMode:          GetString(ps, "RepeatMode"),
		}
		if np != nil {
			playState.PlayMethod = GetString(ps, "PlayMethod")
			if pos := GetInt64(ps, "PositionTicks"); pos > 0 {
				playState.Position = FormatClockTicks(pos)
				playState.PositionSeconds = pos / TicksPerSecond
				playState.PositionTicks = pos
			}
			if rt := GetInt64(np, "RunTimeTicks"); rt > 0 {
				playState.Runtime = FormatClockTicks(rt)
			}
			if playState.AudioStreamIndex != nil {
				playState.AudioStream = sessionStreamLabel(np, "Audio", *playState.AudioStreamIndex)
			}
			if playState.SubtitleStreamIndex != nil {
				if *playState.SubtitleStreamIndex < 0 {
					playState.SubtitleStream = "off"
				} else {
					playState.SubtitleStream = sessionStreamLabel(np, "Subtitle", *playState.SubtitleStreamIndex)
				}
			}
		}
		session.PlayState = playState
	}
	if np == nil {
		return session
	}
	session.Status = "playing"
	if session.PlayState != nil && session.PlayState.IsPaused {
		session.Status = "paused"
	}
	nowPlaying := &NowPlayingInfo{
		ID:         GetString(np, "Id"),
		Name:       GetString(np, "Name"),
		Type:       GetString(np, "Type"),
		SeriesName: GetString(np, "SeriesName"),
	}
	if year := GetIntPtr(np, "ProductionYear"); year != nil {
		nowPlaying.Year = *year
	}
	if rt := GetInt64(np, "RunTimeTicks"); rt > 0 {
		if nowPlaying.Type == "Audio" || nowPlaying.Type == "MusicAlbum" {
			nowPlaying.Duration = FormatTrackTicks(rt)
		} else {
			nowPlaying.RuntimeMinutes = rt / TicksPerMinute
		}
	}
	if isMusicType(nowPlaying.Type) {
		nowPlaying.Artists = ToStringSlice(np["Artists"])
		if nowPlaying.Type != "MusicAlbum" {
			nowPlaying.Album = GetString(np, "Album")
		}
	}
	if pidx := GetInt(np, "ParentIndexNumber"); pidx > 0 {
		nowPlaying.ParentIndexNumber = pidx
	}
	if idx := GetInt(np, "IndexNumber"); idx > 0 {
		nowPlaying.IndexNumber = idx
	}
	session.NowPlaying = nowPlaying
	if ti := ToMap(s["TranscodingInfo"]); ti != nil {
		transcoding := &TranscodingInfo{
			VideoCodec:       GetString(ti, "VideoCodec"),
			AudioCodec:       GetString(ti, "AudioCodec"),
			Container:        GetString(ti, "Container"),
			IsVideoDirect:    GetBool(ti, "IsVideoDirect"),
			IsAudioDirect:    GetBool(ti, "IsAudioDirect"),
			TranscodeReasons: ToStringSlice(ti["TranscodeReasons"]),
		}
		if br := GetInt64(ti, "Bitrate"); br > 0 {
			transcoding.BitrateKbps = br / UnitsPerKilo
		}
		hw := strings.TrimSpace(GetString(ti, "HardwareAccelerationType"))
		switch {
		case hw != "" && !strings.EqualFold(hw, "none"):
			transcoding.HardwareAccel = hw
		case hw != "" && strings.EqualFold(hw, "none") && !transcoding.IsVideoDirect:
			transcoding.HardwareAccel = "software"
		}
		if w, h := GetInt(ti, "Width"), GetInt(ti, "Height"); w > 0 && h > 0 {
			transcoding.Resolution = fmt.Sprintf("%dx%d", w, h)
		}
		if fps := GetFloat(ti, "Framerate"); fps > 0 {
			transcoding.Framerate = math.Round(fps*100) / 100
		}
		if pct := GetFloat(ti, "CompletionPercentage"); pct > 0 {
			transcoding.CompletionPercent = math.Round(pct*10) / 10
		}
		if ch := GetInt(ti, "AudioChannels"); ch > 0 {
			transcoding.AudioChannels = ch
		}
		session.TranscodingInfo = transcoding
	}
	return session
}

// SessionsFrom is SessionFrom over raw sessions. It never returns nil.
func SessionsFrom(sessions []map[string]any) []SessionInfo {
	out := make([]SessionInfo, 0, len(sessions))
	for _, s := range sessions {
		out = append(out, SessionFrom(s))
	}
	return out
}

func sessionStreamLabel(np map[string]any, streamType string, index int) string {
	for _, raw := range ToSlice(np["MediaStreams"]) {
		stm := ToMap(raw)
		if stm == nil || !strings.EqualFold(GetString(stm, "Type"), streamType) {
			continue
		}
		rawIdx, hasIdx := stm["Index"]
		if !hasIdx || rawIdx == nil || GetInt(stm, "Index") != index {
			continue
		}
		if dt := strings.TrimSpace(GetString(stm, "DisplayTitle")); dt != "" {
			return dt
		}
		lang := strings.TrimSpace(GetString(stm, "Language"))
		title := strings.TrimSpace(GetString(stm, "Title"))
		codec := strings.TrimSpace(GetString(stm, "Codec"))
		switch {
		case lang != "" && title != "":
			return fmt.Sprintf("%s (%s)", title, lang)
		case lang != "" && codec != "":
			return fmt.Sprintf("%s (%s)", lang, codec)
		case lang != "":
			return lang
		case title != "":
			return title
		default:
			return codec
		}
	}
	return ""
}

// LibrariesFrom is the list of raw virtual folders as libraries. A library
// with no collection type is mixed. It never returns nil.
func LibrariesFrom(libs []map[string]any) []LibraryInfo {
	items := make([]LibraryInfo, 0, len(libs))
	for _, lib := range libs {
		ct := GetString(lib, "CollectionType")
		if ct == "" {
			ct = "mixed"
		}
		enabled := true
		if opts := ToMap(lib["LibraryOptions"]); opts != nil {
			if raw, ok := opts["Enabled"]; ok && raw != nil {
				if b, ok := raw.(bool); ok {
					enabled = b
				}
			}
		}
		refreshStatus := strings.TrimSpace(GetString(lib, "RefreshStatus"))
		if refreshStatus == "" {
			refreshStatus = "Idle"
		}
		var refreshProgress *float64
		if rawProg, ok := lib["RefreshProgress"]; ok && rawProg != nil {
			var p float64
			hasNum := true
			switch n := rawProg.(type) {
			case float64:
				p = n
			case int:
				p = float64(n)
			case int64:
				p = float64(n)
			default:
				hasNum = false
			}
			if hasNum && (p > 0 || (p >= 0 && !strings.EqualFold(refreshStatus, "Idle"))) {
				rounded := math.Round(p*10) / 10
				if rounded == 0 {
					rounded = 0
				}
				refreshProgress = &rounded
			}
		}
		items = append(items, LibraryInfo{
			Name:            GetString(lib, "Name"),
			CollectionType:  ct,
			ItemID:          GetString(lib, "ItemId"),
			Paths:           ToStringSlice(lib["Locations"]),
			Enabled:         enabled,
			RefreshStatus:   refreshStatus,
			RefreshProgress: refreshProgress,
		})
	}
	return items
}

// LibrariesFromUserViews maps a GET /UserViews response envelope into
// LibraryInfo rows. User views reflect libraries visible to one account and do
// not expose server filesystem paths or VirtualFolder scan progress.
func LibrariesFromUserViews(resp map[string]any) []LibraryInfo {
	rawViews := ToSlice(resp["Items"])
	items := make([]LibraryInfo, 0, len(rawViews))
	for _, raw := range rawViews {
		v := ToMap(raw)
		if v == nil {
			continue
		}
		ct := strings.TrimSpace(GetString(v, "CollectionType"))
		if ct == "" {
			ct = "mixed"
		}
		id := GetString(v, "Id")
		if id == "" {
			id = GetString(v, "ItemId")
		}
		items = append(items, LibraryInfo{
			Name:           GetString(v, "Name"),
			CollectionType: ct,
			ItemID:         id,
			Enabled:        true,
		})
	}
	return items
}

func ExtractUserSummary(u map[string]any) map[string]any {
	user := map[string]any{
		"id":          GetString(u, "Id"),
		"name":        GetString(u, "Name"),
		"is_admin":    false,
		"is_disabled": false,
		"is_hidden":   false,
	}
	if policy := ToMap(u["Policy"]); policy != nil {
		user["is_admin"] = GetBool(policy, "IsAdministrator")
		user["is_disabled"] = GetBool(policy, "IsDisabled")
		user["is_hidden"] = GetBool(policy, "IsHidden")
	}
	if la := GetString(u, "LastActivityDate"); la != "" {
		user["last_activity"] = LocalDateTime(la)
	}
	if ll := GetString(u, "LastLoginDate"); ll != "" {
		user["last_login"] = LocalDateTime(ll)
	}
	return user
}

// ExtractDetailedUser adds the user's policy and configuration to
// ExtractUserSummary. It omits HasPassword, which Jellyfin 12 always reports
// as true, so the field cannot be reported truthfully across the supported
// servers.
func ExtractDetailedUser(u map[string]any) map[string]any {
	user := ExtractUserSummary(u)

	if policy := ToMap(u["Policy"]); policy != nil {
		// Library access
		if GetBool(policy, "EnableAllFolders") {
			user["enable_all_folders"] = true
		} else {
			user["enable_all_folders"] = false
			if ids := ToStringSlice(policy["EnabledFolders"]); len(ids) > 0 {
				user["enabled_folders"] = ids
			} else {
				user["enabled_folders"] = []string{}
			}
		}
		// Parental controls (explicitly null/empty when unrestricted so callers do not guess)
		if mr := GetIntPtr(policy, "MaxParentalRating"); mr != nil {
			user["max_parental_rating"] = *mr
		} else {
			user["max_parental_rating"] = nil
		}
		user["blocked_tags"] = NonNilSlice(ToStringSlice(policy["BlockedTags"]))
		if _, ok := policy["AllowedTags"]; ok {
			user["allowed_tags"] = NonNilSlice(ToStringSlice(policy["AllowedTags"]))
		}
		if _, ok := policy["BlockUnratedItems"]; ok {
			user["block_unrated_items"] = NonNilSlice(ToStringSlice(policy["BlockUnratedItems"]))
		}
		if _, ok := policy["AccessSchedules"]; ok {
			user["access_schedules"] = NonNilSlice(ToSlice(policy["AccessSchedules"]))
		}
		if authID := strings.TrimSpace(GetString(policy, "AuthenticationProviderId")); authID != "" {
			user["authentication_provider_id"] = authID
			if strings.HasSuffix(authID, ".DefaultAuthenticationProvider") || authID == "Default" {
				user["authentication_provider"] = "Default (local Jellyfin password)"
			}
		}
		// Key permissions (explicit booleans when present in Policy)
		if _, ok := policy["EnableRemoteAccess"]; ok {
			user["remote_access"] = GetBool(policy, "EnableRemoteAccess")
		}
		if _, ok := policy["EnableContentDownloading"]; ok {
			user["enable_content_downloading"] = GetBool(policy, "EnableContentDownloading")
		}
		if GetBool(policy, "EnableContentDeletion") {
			user["can_delete_content"] = true
		}
		if _, ok := policy["EnableLiveTvAccess"]; ok {
			user["enable_live_tv_access"] = GetBool(policy, "EnableLiveTvAccess")
		}
		if _, ok := policy["EnableLiveTvManagement"]; ok {
			user["enable_live_tv_management"] = GetBool(policy, "EnableLiveTvManagement")
		}
		if _, ok := policy["EnableMediaPlayback"]; ok {
			user["enable_media_playback"] = GetBool(policy, "EnableMediaPlayback")
		}
		if _, ok := policy["EnableAudioPlaybackTranscoding"]; ok {
			user["enable_audio_playback_transcoding"] = GetBool(policy, "EnableAudioPlaybackTranscoding")
		}
		if _, ok := policy["EnableVideoPlaybackTranscoding"]; ok {
			user["enable_video_playback_transcoding"] = GetBool(policy, "EnableVideoPlaybackTranscoding")
		}
		if _, ok := policy["EnablePlaybackRemuxing"]; ok {
			user["enable_playback_remuxing"] = GetBool(policy, "EnablePlaybackRemuxing")
		}
		if _, ok := policy["EnableAllDevices"]; ok {
			user["enable_all_devices"] = GetBool(policy, "EnableAllDevices")
			if !GetBool(policy, "EnableAllDevices") {
				user["enabled_devices"] = NonNilSlice(ToStringSlice(policy["EnabledDevices"]))
			}
		}
		// Limits (explicit 0 = unlimited when present in Policy)
		if _, ok := policy["MaxActiveSessions"]; ok {
			user["max_active_sessions"] = GetInt(policy, "MaxActiveSessions")
		}
		if _, ok := policy["RemoteClientBitrateLimit"]; ok {
			user["remote_bitrate_limit"] = GetInt64(policy, "RemoteClientBitrateLimit")
		}
		if la := GetInt(policy, "InvalidLoginAttemptCount"); la > 0 {
			user["invalid_login_attempt_count"] = la
		}
		if spa := strings.TrimSpace(GetString(policy, "SyncPlayAccess")); spa != "" {
			user["sync_play_access"] = spa
		}
	}

	if config := ToMap(u["Configuration"]); config != nil {
		prefs := map[string]any{
			"subtitle_language":        GetString(config, "SubtitleLanguagePreference"),
			"audio_language":           GetString(config, "AudioLanguagePreference"),
			"subtitle_mode":            GetString(config, "SubtitleMode"),
			"play_default_audio":       GetBool(config, "PlayDefaultAudioTrack"),
			"next_episode_auto_play":   GetBool(config, "EnableNextEpisodeAutoPlay"),
			"display_missing_episodes": GetBool(config, "DisplayMissingEpisodes"),
		}
		if _, ok := config["RememberAudioSelections"]; ok {
			prefs["remember_audio_selections"] = GetBool(config, "RememberAudioSelections")
		}
		if _, ok := config["RememberSubtitleSelections"]; ok {
			prefs["remember_subtitle_selections"] = GetBool(config, "RememberSubtitleSelections")
		}
		if _, ok := config["HidePlayedInLatest"]; ok {
			prefs["hide_played_in_latest"] = GetBool(config, "HidePlayedInLatest")
		}
		user["preferences"] = prefs
	}

	return user
}

// LiveTVProgramFrom projects a Live TV program BaseItemDto into LiveTVProgramInfo.
// When detailed is true, full overview, cast/crew People, and ExternalUrls are included.
func LiveTVProgramFrom(m map[string]any, detailed bool) LiveTVProgramInfo {
	if m == nil {
		return LiveTVProgramInfo{}
	}
	p := LiveTVProgramInfo{
		ID:              GetString(m, "Id"),
		Name:            GetString(m, "Name"),
		EpisodeTitle:    GetString(m, "EpisodeTitle"),
		ChannelID:       GetString(m, "ChannelId"),
		ChannelNumber:   firstNonEmpty(GetString(m, "ChannelNumber"), GetString(m, "Number")),
		ChannelName:     GetString(m, "ChannelName"),
		OfficialRating:  GetString(m, "OfficialRating"),
		CommunityRating: GetFloat(m, "CommunityRating"),
		Genres:          ToStringSlice(m["Genres"]),
		IsLive:          GetBool(m, "IsLive"),
		IsPremiere:      GetBool(m, "IsPremiere"),
		IsRepeat:        GetBool(m, "IsRepeat"),
		IsMovie:         GetBool(m, "IsMovie"),
		IsSeries:        GetBool(m, "IsSeries"),
		IsSports:        GetBool(m, "IsSports"),
		IsNews:          GetBool(m, "IsNews"),
		IsKids:          GetBool(m, "IsKids"),
		TimerID:         GetString(m, "TimerId"),
		SeriesTimerID:   GetString(m, "SeriesTimerId"),
	}
	if sd := GetString(m, "StartDate"); sd != "" {
		p.StartTime = LocalDateTime(sd)
	}
	if ed := GetString(m, "EndDate"); ed != "" {
		p.EndTime = LocalDateTime(ed)
	}
	if rt := GetInt64(m, "RunTimeTicks"); rt > 0 {
		p.RuntimeMinutes = rt / TicksPerMinute
	}
	if yr := GetInt(m, "ProductionYear"); yr > 0 {
		p.Year = yr
	}
	if sNum := GetIntPtr(m, "ParentIndexNumber"); sNum != nil && *sNum >= 0 {
		p.SeasonNumber = sNum
	}
	if eNum := GetIntPtr(m, "IndexNumber"); eNum != nil && *eNum >= 0 {
		p.EpisodeNumber = eNum
	}
	ov := GetString(m, "Overview")
	if detailed {
		p.Overview = ov
		people := make([]PersonInfo, 0)
		for _, rawP := range ToSlice(m["People"]) {
			pm := ToMap(rawP)
			if pm == nil || GetString(pm, "Name") == "" {
				continue
			}
			people = append(people, PersonInfo{
				ID:   GetString(pm, "Id"),
				Name: GetString(pm, "Name"),
				Type: GetString(pm, "Type"),
				Role: GetString(pm, "Role"),
			})
		}
		p.People = &people
		ext := make(map[string]string)
		for _, rawU := range ToSlice(m["ExternalUrls"]) {
			um := ToMap(rawU)
			if um != nil && GetString(um, "Name") != "" && GetString(um, "Url") != "" {
				ext[GetString(um, "Name")] = GetString(um, "Url")
			}
		}
		if len(ext) > 0 {
			p.ExternalURLs = &ext
		}
	} else {
		p.Overview = Truncate(ov, OverviewMaxLen)
	}
	return p
}

// LiveTVChannelFrom projects a Live TV channel BaseItemDto into LiveTVChannelInfo.
func LiveTVChannelFrom(m map[string]any, detailed bool) LiveTVChannelInfo {
	if m == nil {
		return LiveTVChannelInfo{}
	}
	ch := LiveTVChannelInfo{
		ID:          GetString(m, "Id"),
		Name:        GetString(m, "Name"),
		Number:      firstNonEmpty(GetString(m, "Number"), GetString(m, "ChannelNumber")),
		ChannelType: GetString(m, "ChannelType"),
		ServiceName: GetString(m, "ServiceName"),
	}
	if ud := ToMap(m["UserData"]); ud != nil {
		ch.Favorite = GetBool(ud, "IsFavorite")
	}
	if cp := ToMap(m["CurrentProgram"]); cp != nil && (GetString(cp, "Name") != "" || GetString(cp, "Id") != "") {
		prog := LiveTVProgramFrom(cp, false)
		ch.CurrentProgram = &prog
	}
	if detailed {
		for _, rawSrc := range ToSlice(m["MediaSources"]) {
			if sm := ToMap(rawSrc); sm != nil {
				ms, _ := mediaSourceFrom(sm, "LiveTvChannel")
				ch.MediaSources = append(ch.MediaSources, ms)
			}
		}
		if len(ch.MediaSources) == 0 && len(ToSlice(m["MediaStreams"])) > 0 {
			ms, _ := mediaSourceFrom(m, "LiveTvChannel")
			ch.MediaSources = append(ch.MediaSources, ms)
		}
	}
	return ch
}

// LiveTVRecordingFrom projects a DVR recording BaseItemDto into LiveTVRecordingInfo.
func LiveTVRecordingFrom(m map[string]any, detailed bool) LiveTVRecordingInfo {
	if m == nil {
		return LiveTVRecordingInfo{}
	}
	genres := ToStringSlice(m["Genres"])
	hasGenre := func(want string) bool {
		for _, g := range genres {
			if strings.EqualFold(strings.TrimSpace(g), want) {
				return true
			}
		}
		return false
	}
	itemType := GetString(m, "Type")
	rec := LiveTVRecordingInfo{
		ID:            GetString(m, "Id"),
		Name:          GetString(m, "Name"),
		SeriesName:    GetString(m, "SeriesName"),
		EpisodeTitle:  GetString(m, "EpisodeTitle"),
		ChannelID:     GetString(m, "ChannelId"),
		ChannelName:   GetString(m, "ChannelName"),
		Status:        GetString(m, "Status"),
		Genres:        genres,
		IsMovie:       GetBool(m, "IsMovie") || strings.EqualFold(itemType, "Movie") || hasGenre("Movie"),
		IsSeries:      GetBool(m, "IsSeries") || strings.EqualFold(itemType, "Episode") || GetString(m, "SeriesName") != "",
		IsNews:        GetBool(m, "IsNews") || hasGenre("News"),
		IsSports:      GetBool(m, "IsSports") || hasGenre("Sports"),
		IsKids:        GetBool(m, "IsKids") || hasGenre("Kids") || hasGenre("Children"),
		TimerID:       GetString(m, "TimerId"),
		SeriesTimerID: GetString(m, "SeriesTimerId"),
		Path:          GetString(m, "Path"),
	}
	if rec.Status == "" && rec.Path != "" {
		rec.Status = "Completed"
	}
	if sd := GetString(m, "StartDate"); sd != "" {
		rec.StartTime = LocalDateTime(sd)
	}
	if ed := GetString(m, "EndDate"); ed != "" {
		rec.EndTime = LocalDateTime(ed)
	}
	if dc := GetString(m, "DateCreated"); dc != "" {
		rec.DateCreated = LocalDateTime(dc)
	}
	if rt := GetInt64(m, "RunTimeTicks"); rt > 0 {
		rec.RuntimeMinutes = rt / TicksPerMinute
	}
	if detailed {
		rec.Overview = GetString(m, "Overview")
	} else {
		rec.Overview = Truncate(GetString(m, "Overview"), OverviewMaxLen)
	}
	if ud := ToMap(m["UserData"]); ud != nil {
		rec.Played = GetBool(ud, "Played")
		rec.Favorite = GetBool(ud, "IsFavorite")
		rec.Progress = progressOf(ud)
	}
	var sources []MediaSourceInfo
	for _, rawSrc := range ToSlice(m["MediaSources"]) {
		if sm := ToMap(rawSrc); sm != nil {
			if rec.SizeBytes == 0 {
				rec.SizeBytes = GetInt64(sm, "Size")
			}
			ms, _ := mediaSourceFrom(sm, itemType)
			sources = append(sources, ms)
		}
	}
	if len(sources) == 0 && (len(ToSlice(m["MediaStreams"])) > 0 || GetInt64(m, "Size") > 0) {
		if rec.SizeBytes == 0 {
			rec.SizeBytes = GetInt64(m, "Size")
		}
		ms, _ := mediaSourceFrom(m, itemType)
		sources = append(sources, ms)
	}
	if rec.SizeBytes > 0 {
		rec.SizeMB = math.Round(float64(rec.SizeBytes)/1e4) / 100
	}
	if len(sources) > 0 {
		rec.VideoCodec = sources[0].VideoCodec
		rec.Resolution = sources[0].Resolution
		if len(sources[0].AudioStreams) > 0 {
			rec.AudioCodec = sources[0].AudioStreams[0].Codec
		}
		if detailed {
			rec.MediaSources = sources
		}
	}
	return rec
}

// LiveTVTimerFrom projects a TimerInfoDto into a compact LiveTVTimerInfo,
// omitting multi-kilobyte nested ProgramInfo payloads.
func LiveTVTimerFrom(m map[string]any) LiveTVTimerInfo {
	if m == nil {
		return LiveTVTimerInfo{}
	}
	epTitle := GetString(m, "EpisodeTitle")
	if epTitle == "" {
		if pi := ToMap(m["ProgramInfo"]); pi != nil {
			epTitle = GetString(pi, "EpisodeTitle")
		}
	}
	t := LiveTVTimerInfo{
		ID:                    GetString(m, "Id"),
		Name:                  GetString(m, "Name"),
		EpisodeTitle:          epTitle,
		ProgramID:             GetString(m, "ProgramId"),
		ChannelID:             GetString(m, "ChannelId"),
		ChannelNumber:         firstNonEmpty(GetString(m, "ChannelNumber"), GetString(ToMap(m["ProgramInfo"]), "ChannelNumber")),
		ChannelName:           GetString(m, "ChannelName"),
		SeriesTimerID:         GetString(m, "SeriesTimerId"),
		Status:                GetString(m, "Status"),
		PrePaddingSeconds:     GetInt(m, "PrePaddingSeconds"),
		PostPaddingSeconds:    GetInt(m, "PostPaddingSeconds"),
		IsPrePaddingRequired:  GetBool(m, "IsPrePaddingRequired"),
		IsPostPaddingRequired: GetBool(m, "IsPostPaddingRequired"),
		Priority:              GetInt(m, "Priority"),
		KeepUntil:             GetString(m, "KeepUntil"),
	}
	if sd := GetString(m, "StartDate"); sd != "" {
		t.StartDate = LocalDateTime(sd)
	}
	if ed := GetString(m, "EndDate"); ed != "" {
		t.EndDate = LocalDateTime(ed)
	}
	return t
}

// LiveTVSeriesTimerFrom projects a SeriesTimerInfoDto into LiveTVSeriesTimerInfo
// with StartDate, EndDate, and DateCreated localized to the server timezone.
func LiveTVSeriesTimerFrom(m map[string]any) LiveTVSeriesTimerInfo {
	if m == nil {
		return LiveTVSeriesTimerInfo{}
	}
	st := LiveTVSeriesTimerInfo{
		ID:                    GetString(m, "Id"),
		Name:                  GetString(m, "Name"),
		ProgramID:             GetString(m, "ProgramId"),
		ChannelID:             GetString(m, "ChannelId"),
		ChannelName:           GetString(m, "ChannelName"),
		RecordAnyTime:         GetBool(m, "RecordAnyTime"),
		RecordAnyChannel:      GetBool(m, "RecordAnyChannel"),
		RecordNewOnly:         GetBool(m, "RecordNewOnly"),
		SkipEpisodesInLibrary: GetBool(m, "SkipEpisodesInLibrary"),
		KeepUpTo:              GetInt(m, "KeepUpTo"),
		KeepUntil:             GetString(m, "KeepUntil"),
		Priority:              GetInt(m, "Priority"),
		PrePaddingSeconds:     GetInt(m, "PrePaddingSeconds"),
		PostPaddingSeconds:    GetInt(m, "PostPaddingSeconds"),
		IsPrePaddingRequired:  GetBool(m, "IsPrePaddingRequired"),
		IsPostPaddingRequired: GetBool(m, "IsPostPaddingRequired"),
		Days:                  ToStringSlice(m["Days"]),
		DayPattern:            GetString(m, "DayPattern"),
	}
	if sd := GetString(m, "StartDate"); sd != "" {
		st.StartDate = LocalDateTime(sd)
	}
	if ed := GetString(m, "EndDate"); ed != "" {
		st.EndDate = LocalDateTime(ed)
	}
	if dc := GetString(m, "DateCreated"); dc != "" {
		st.DateCreated = LocalDateTime(dc)
	}
	return st
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
