package jellyfin

import (
	"fmt"
	"net/url"
	"strings"
)

// MediaItemFrom is the compact form of a raw Jellyfin item, as lists show
// it. The overview is truncated to OverviewMaxLen. last_played and date_added
// are set by the callers whose lists are ordered or filtered by them.
func MediaItemFrom(m map[string]any) MediaItem {
	if m == nil {
		return MediaItem{}
	}
	item := MediaItem{
		ID:   GetString(m, "Id"),
		Name: GetString(m, "Name"),
		Type: GetString(m, "Type"),
	}
	if year := GetIntPtr(m, "ProductionYear"); year != nil {
		item.Year = *year
	}
	item.Overview = Truncate(GetString(m, "Overview"), OverviewMaxLen)
	if rating := GetFloat(m, "CommunityRating"); rating > 0 {
		item.CommunityRating = rating
	}
	if cr := GetFloat(m, "CriticRating"); cr > 0 {
		item.CriticRating = cr
	}
	item.OfficialRating = GetString(m, "OfficialRating")
	if strings.EqualFold(item.Type, "Series") {
		item.Status = GetString(m, "Status")
	}
	if strings.EqualFold(GetString(m, "LocationType"), "Virtual") {
		item.LocationType = "Virtual"
	}
	if et := strings.TrimSpace(GetString(m, "ExtraType")); et != "" && !strings.EqualFold(et, "Unknown") {
		item.ExtraType = et
	}
	music := isMusicType(item.Type)
	if rt := GetInt64(m, "RunTimeTicks"); rt > 0 {
		// A track's or album's length is given to the second: whole minutes
		// would show a 3:59 track as 3, drop anything under a minute, and
		// make an 11:46 album read as 11 minutes.
		if item.Type == "Audio" || item.Type == "MusicAlbum" {
			item.Duration = FormatTrackTicks(rt)
		} else {
			item.RuntimeMinutes = rt / TicksPerMinute
		}
	}
	if music {
		item.Artists = ToStringSlice(m["Artists"])
		if aa := GetString(m, "AlbumArtist"); aa != "" && (len(item.Artists) != 1 || item.Artists[0] != aa) {
			item.AlbumArtist = aa
		}
		if item.Type != "MusicAlbum" {
			item.Album = GetString(m, "Album")
		}
		if strings.EqualFold(item.Type, "Audio") || strings.EqualFold(item.Type, "MusicVideo") {
			if rawHL, ok := m["HasLyrics"]; ok && rawHL != nil {
				if b, ok := rawHL.(bool); ok {
					item.HasLyrics = &b
				}
			}
		}
	}
	if w, h := GetInt(m, "Width"), GetInt(m, "Height"); w > 0 && h > 0 && GetString(m, "MediaType") != "Photo" && GetString(m, "Type") != "Photo" {
		item.Resolution = fmt.Sprintf("%dx%d", w, h)
	}
	if ud := ToMap(m["UserData"]); ud != nil {
		item.Played = GetBool(ud, "Played")
		if !strings.EqualFold(item.Type, "Series") {
			item.Progress = progressOf(ud)
		}
		item.Favorite = GetBool(ud, "IsFavorite")
		if rawLikes, ok := ud["Likes"]; ok && rawLikes != nil {
			if b, ok := rawLikes.(bool); ok {
				item.Liked = &b
			}
		}
		if strings.EqualFold(item.Type, "Series") || strings.EqualFold(item.Type, "Season") {
			if unp := GetIntPtr(ud, "UnplayedItemCount"); unp != nil {
				item.UnplayedCount = unp
			}
		}
	}
	item.SeriesName = GetString(m, "SeriesName")
	_, hasIdx := m["IndexNumber"]
	_, hasPidx := m["ParentIndexNumber"]
	hasValidIdx := hasIdx && m["IndexNumber"] != nil
	hasValidPidx := hasPidx && m["ParentIndexNumber"] != nil
	idx := GetInt(m, "IndexNumber")
	pidx := GetInt(m, "ParentIndexNumber")
	isEpisode := strings.EqualFold(item.Type, "Episode")
	isSeason := strings.EqualFold(item.Type, "Season")
	if hasValidIdx && (idx > 0 || (idx == 0 && (isEpisode || isSeason))) {
		v := idx
		item.IndexNumber = &v
	}
	if hasValidPidx && (pidx > 0 || (pidx == 0 && isEpisode)) {
		v := pidx
		item.ParentIndexNumber = &v
	}
	if isEpisode && hasValidPidx && hasValidIdx && pidx >= 0 && idx >= 0 {
		item.EpisodeCode = fmt.Sprintf("S%02dE%02d", pidx, idx)
	}
	// Only Live TV programs and recordings carry a StartDate, and for them
	// StartDate and EndDate are instants. A series' EndDate is a calendar day
	// instead, which is why EndDate is read only beside a StartDate.
	if start := GetString(m, "StartDate"); start != "" {
		item.StartTime = LocalDateTime(start)
		if end := GetString(m, "EndDate"); end != "" {
			item.EndTime = LocalDateTime(end)
		}
		item.ChannelName = GetString(m, "ChannelName")
	}
	if isContainerCountType(item.Type) {
		if _, hasCC := m["ChildCount"]; hasCC && m["ChildCount"] != nil {
			cc := GetInt(m, "ChildCount")
			item.ChildCount = &cc
		}
	}
	return item
}

func isContainerCountType(itemType string) bool {
	switch itemType {
	case "BoxSet", "Playlist", "MusicAlbum", "Folder", "PhotoAlbum":
		return true
	default:
		return false
	}
}

// isMusicType reports whether items of this type carry artists and an album.
func isMusicType(itemType string) bool {
	return itemType == "Audio" || itemType == "MusicAlbum" || itemType == "MusicVideo"
}

// MediaItemsFrom is MediaItemFrom over a list of raw items, skipping entries
// that are not objects. It never returns nil.
func MediaItemsFrom(items []any) []MediaItem {
	out := make([]MediaItem, 0, len(items))
	for _, raw := range items {
		if m := ToMap(raw); m != nil {
			out = append(out, MediaItemFrom(m))
		}
	}
	return out
}

// ItemsFrom is MediaItemsFrom over the Items of a query result.
func ItemsFrom(result map[string]any) []MediaItem {
	return MediaItemsFrom(ToSlice(result["Items"]))
}

// progressOf is a user-data PlayedPercentage as a whole percentage, or ""
// when playback is not in progress.
func progressOf(ud map[string]any) string {
	if pct := GetFloat(ud, "PlayedPercentage"); pct > 0 {
		return fmt.Sprintf("%.0f%%", pct)
	}
	return ""
}

// LastPlayedOf is a raw item's LastPlayedDate as Jellyfin reports it, or ""
// when the user never played it.
func LastPlayedOf(m map[string]any) string {
	if ud := ToMap(m["UserData"]); ud != nil {
		return GetString(ud, "LastPlayedDate")
	}
	return ""
}

// DetailedItemFrom is the full form of a raw Jellyfin item, as
// jellyfin_get_item and the item resource show it.
func DetailedItemFrom(m map[string]any) DetailedItemOutput {
	return DetailedItemFromWithPeopleLimit(m, MaxPeopleInDetail)
}

// DetailedItemFromWithPeopleLimit is DetailedItemFrom with a caller-chosen cap
// on non-Director/Writer cast and crew entries (defaulting to MaxPeopleInDetail
// when peopleLimit <= 0).
func DetailedItemFromWithPeopleLimit(m map[string]any, peopleLimit int) DetailedItemOutput {
	if peopleLimit <= 0 {
		peopleLimit = MaxPeopleInDetail
	}
	compact := MediaItemFrom(m)
	item := DetailedItemOutput{
		ID:                compact.ID,
		Name:              compact.Name,
		OriginalTitle:     GetString(m, "OriginalTitle"),
		Type:              compact.Type,
		Year:              compact.Year,
		Overview:          GetString(m, "Overview"),
		ParentID:          GetString(m, "ParentId"),
		SeriesID:          GetString(m, "SeriesId"),
		SeasonID:          GetString(m, "SeasonId"),
		CommunityRating:   compact.CommunityRating,
		OfficialRating:    compact.OfficialRating,
		RuntimeMinutes:    compact.RuntimeMinutes,
		Duration:          compact.Duration,
		AlbumArtist:       compact.AlbumArtist,
		SeriesName:        compact.SeriesName,
		IndexNumber:       compact.IndexNumber,
		ParentIndexNumber: compact.ParentIndexNumber,
	}

	// Dates
	if dc := GetString(m, "DateCreated"); dc != "" {
		item.DateAdded = LocalDate(dc)
	}
	item.PremiereDate = Truncate(GetString(m, "PremiereDate"), DateOnlyLen)
	item.EndDate = Truncate(GetString(m, "EndDate"), DateOnlyLen)
	item.OriginalLanguage = GetString(m, "OriginalLanguage")

	if cr := GetFloat(m, "CriticRating"); cr > 0 {
		item.CriticRating = cr
	}

	item.Taglines = ToStringSlice(m["Taglines"])
	// The list fields serialize as [] when empty, so that "none" is stated
	// and a metadata update that replaces a list can be judged from them.
	item.Genres = NonNilSlice(ToStringSlice(m["Genres"]))
	item.Tags = NonNilSlice(ToStringSlice(m["Tags"]))
	if rawLock, hasLock := m["LockData"]; hasLock && rawLock != nil {
		ld := GetBool(m, "LockData")
		item.LockData = &ld
	}
	item.LockedFields = NonNilSlice(ToStringSlice(m["LockedFields"]))
	item.Studios = []string{}
	for _, s := range ToSlice(m["Studios"]) {
		if sm := ToMap(s); sm != nil {
			item.Studios = append(item.Studios, GetString(sm, "Name"))
		}
	}

	rawPeopleSlice := ToSlice(m["People"])
	rawPeople := make([]PersonInfo, 0, len(rawPeopleSlice))
	for _, p := range rawPeopleSlice {
		pm := ToMap(p)
		if pm == nil {
			continue
		}
		rawPeople = append(rawPeople, PersonInfo{
			ID:   GetString(pm, "Id"),
			Name: GetString(pm, "Name"),
			Type: GetString(pm, "Type"),
			Role: GetString(pm, "Role"),
		})
	}
	if len(rawPeople) > 0 {
		item.PeopleTotal = len(rawPeople)
		if len(rawPeople) <= peopleLimit {
			item.People = rawPeople
			item.PeopleTruncated = BoolPtr(false)
		} else {
			otherKept := 0
			keptCrew := 0
			for _, p := range rawPeople {
				if strings.EqualFold(p.Type, "Director") || strings.EqualFold(p.Type, "Writer") {
					item.People = append(item.People, p)
					keptCrew++
				} else if otherKept < peopleLimit {
					item.People = append(item.People, p)
					otherKept++
				}
			}
			truncated := len(item.People) < len(rawPeople)
			item.PeopleTruncated = BoolPtr(truncated)
			if truncated {
				if keptCrew > 0 {
					item.Notes = append(item.Notes, fmt.Sprintf("people lists %d of %d cast and crew (every Director and Writer plus the first %d other cast and crew; pass people_limit up to %d for the full list).", len(item.People), len(rawPeople), peopleLimit, MaxLimitCap))
				} else {
					item.Notes = append(item.Notes, fmt.Sprintf("people lists the first %d of %d cast and crew (pass people_limit up to %d for the full list).", len(item.People), len(rawPeople), MaxLimitCap))
				}
			}
		}
	}

	// Chapters, each with its start as a clock time to read and in ticks to
	// seek to.
	for _, c := range ToSlice(m["Chapters"]) {
		cm := ToMap(c)
		if cm == nil {
			continue
		}
		ticks := GetNum[int64](cm, "StartPositionTicks")
		item.Chapters = append(item.Chapters, ChapterInfo{
			Name:       GetString(cm, "Name"),
			Start:      FormatClockTicks(ticks),
			StartTicks: ticks,
		})
	}

	// Provider IDs (IMDb, TMDB, TVDB) and external URLs always serialize as {}
	// when none are stored, so "no IMDb ID" is stated explicitly rather than omitted.
	providerIDs := map[string]string{}
	externalURLs := map[string]string{}
	if pids := ToMap(m["ProviderIds"]); pids != nil {
		for k, v := range pids {
			if s, ok := v.(string); ok && s != "" {
				providerIDs[k] = s
			}
		}
		for k, v := range BuildProviderLinks(providerIDs, item.Type) {
			externalURLs[k] = v
		}
	}
	for _, rawURL := range ToSlice(m["ExternalUrls"]) {
		um := ToMap(rawURL)
		if um == nil {
			continue
		}
		name := strings.TrimSpace(GetString(um, "Name"))
		u := strings.TrimSpace(GetString(um, "Url"))
		if name == "" || u == "" {
			continue
		}
		switch {
		case strings.EqualFold(name, "TMDB"), strings.EqualFold(name, "TheMovieDb"):
			name = "TMDb"
		case strings.EqualFold(name, "IMDB"):
			name = "IMDb"
		case strings.EqualFold(name, "TheTVDB"):
			name = "TVDB"
		}
		alreadyPresent := false
		for existingKey, existingURL := range externalURLs {
			if strings.EqualFold(existingKey, name) || existingURL == u {
				alreadyPresent = true
				break
			}
		}
		if !alreadyPresent {
			externalURLs[name] = u
		}
	}
	item.ProviderIDs = &providerIDs
	item.ExternalURLs = &externalURLs
	item.LocalTrailerCount = GetIntPtr(m, "LocalTrailerCount")
	if trailers := RemoteTrailersFrom(m); len(trailers) > 0 {
		item.RemoteTrailers = trailers
	}

	if ud := ToMap(m["UserData"]); ud != nil {
		userData := &UserDataInfo{
			Played:   GetBool(ud, "Played"),
			Favorite: GetBool(ud, "IsFavorite"),
		}
		if pc := GetInt(ud, "PlayCount"); pc > 0 {
			userData.PlayCount = pc
		}
		if pct := GetFloat(ud, "PlayedPercentage"); pct > 0 {
			userData.PlayedPercentage = pct
		}
		if rawPos, hasPos := ud["PlaybackPositionTicks"]; hasPos && rawPos != nil {
			pos := GetNum[int64](ud, "PlaybackPositionTicks")
			if pos > 0 {
				userData.ResumePosition = FormatClockTicks(pos)
				userData.ResumeTicks = &pos
			} else {
				zero := int64(0)
				userData.ResumePosition = "none"
				userData.ResumeTicks = &zero
			}
		}
		if lp := GetString(ud, "LastPlayedDate"); lp != "" {
			userData.LastPlayed = LocalDate(lp)
		}
		item.UserData = userData
	}

	item.FilePath = GetString(m, "Path")

	hasVideoSource := false
	for _, src := range ToSlice(m["MediaSources"]) {
		if sm := ToMap(src); sm != nil {
			ms, hasVideo := mediaSourceFrom(sm, item.Type)
			hasVideoSource = hasVideoSource || hasVideo
			item.MediaSources = append(item.MediaSources, ms)
		}
	}
	if len(item.MediaSources) > 0 {
		item.MediaSources[0].IsDefault = true
	} else if item.Type == "Series" || item.Type == "Season" {
		item.Notes = append(item.Notes, "Series and Season items have no media files or streams of their own; streams live on individual episodes. For total disk size of a Series or Season, call jellyfin_analytics action=library_size with parent_id set to this Series or Season ID and type='Episode' instead of looping jellyfin_get_item. To inspect streams on one episode, list episodes with jellyfin_tv_shows action=episodes, then call jellyfin_get_item on one episode ID, and state in your answer that a Series or Season has no streams of its own and name the episode you inspected.")
	}

	item.Artists = ToStringSlice(m["Artists"])
	item.Album = GetString(m, "Album")
	item.Status = GetString(m, "Status")
	if hasSubs := GetBool(m, "HasSubtitles"); hasSubs || hasVideoSource || isDetailedVideoType(item.Type) {
		item.HasSubtitles = BoolPtr(hasSubs)
	}
	if hasLyrics := GetBool(m, "HasLyrics"); hasLyrics || item.Type == "Audio" {
		item.HasLyrics = BoolPtr(hasLyrics)
	}
	if cc := GetInt(m, "ChildCount"); cc > 0 {
		item.ChildCount = cc
	}
	if ric := GetInt(m, "RecursiveItemCount"); ric > 0 {
		item.RecursiveItemCount = ric
	}
	return item
}

func isDetailedVideoType(itemType string) bool {
	switch itemType {
	case "Movie", "Episode", "MusicVideo", "Video":
		return true
	default:
		return false
	}
}

func isStillImageVideoCodec(codec string) bool {
	switch strings.ToLower(strings.TrimSpace(codec)) {
	case "mjpeg", "png", "bmp", "gif", "webp", "tiff", "jpeg", "jpg":
		return true
	default:
		return false
	}
}

func applyVideoStream(source *MediaSourceInfo, stm map[string]any) {
	source.VideoCodec = GetString(stm, "Codec")
	if br := GetInt64(stm, "BitRate"); br > 0 {
		source.VideoBitrateKbps = br / UnitsPerKilo
	}
	w, h := GetInt(stm, "Width"), GetInt(stm, "Height")
	if w > 0 && h > 0 {
		source.Resolution = fmt.Sprintf("%dx%d", w, h)
	}
	source.VideoProfile = GetString(stm, "Profile")
	if bitDepth := GetInt(stm, "BitDepth"); bitDepth > 0 {
		source.VideoBitDepth = bitDepth
	}
	source.VideoRange = GetString(stm, "VideoRange")
	if rangeType := GetString(stm, "VideoRangeType"); rangeType != "Unknown" {
		source.VideoRangeType = rangeType
	}
	source.DvProfile = GetIntPtr(stm, "DvProfile")
}

// mediaSourceFrom is a raw media source with its video, audio, and subtitle
// streams. Bitrate is in kbps and size in megabytes, both base 10. Video
// sources serialize an empty subtitle_streams slice as [] so "no subtitle
// tracks" is stated explicitly, while embedded cover-art image streams on
// Audio items (and attached cover art ahead of a real video stream) are skipped.
func mediaSourceFrom(sm map[string]any, itemType string) (MediaSourceInfo, bool) {
	source := MediaSourceInfo{
		ID:        GetString(sm, "Id"),
		Name:      GetString(sm, "Name"),
		Container: GetString(sm, "Container"),
		Path:      GetString(sm, "Path"),
	}
	if br := GetInt64(sm, "Bitrate"); br > 0 {
		source.BitrateKbps = br / UnitsPerKilo
	}
	if sz := GetInt64(sm, "Size"); sz > 0 {
		source.SizeMB = sz / BytesPerDecimalMB
	}
	var primaryVideo, fallbackImageVideo map[string]any
	var subs []SubtitleStreamInfo
	for _, st := range ToSlice(sm["MediaStreams"]) {
		stm := ToMap(st)
		if stm == nil {
			continue
		}
		switch GetString(stm, "Type") {
		case "Video":
			if isStillImageVideoCodec(GetString(stm, "Codec")) {
				if fallbackImageVideo == nil && !strings.EqualFold(itemType, "Audio") {
					fallbackImageVideo = stm
				}
				continue
			}
			if primaryVideo == nil {
				primaryVideo = stm
			}
		case "Audio":
			audio := AudioStreamInfo{
				Index:         GetInt(stm, "Index"),
				Codec:         GetString(stm, "Codec"),
				Profile:       GetString(stm, "Profile"),
				ChannelLayout: GetString(stm, "ChannelLayout"),
				Language:      GetString(stm, "Language"),
				Title:         GetString(stm, "Title"),
				DisplayTitle:  GetString(stm, "DisplayTitle"),
				IsDefault:     GetBool(stm, "IsDefault"),
			}
			if sf := GetString(stm, "AudioSpatialFormat"); sf != "" && !strings.EqualFold(sf, "None") {
				audio.SpatialFormat = sf
			}
			if br := GetInt64(stm, "BitRate"); br > 0 {
				audio.BitrateKbps = br / UnitsPerKilo
			}
			if ch := GetInt(stm, "Channels"); ch > 0 {
				audio.Channels = ch
			}
			source.AudioStreams = append(source.AudioStreams, audio)
		case "Subtitle":
			subs = append(subs, SubtitleStreamInfo{
				Index:             GetInt(stm, "Index"),
				Codec:             GetString(stm, "Codec"),
				Language:          GetString(stm, "Language"),
				Title:             GetString(stm, "Title"),
				DisplayTitle:      GetString(stm, "DisplayTitle"),
				IsExternal:        GetBool(stm, "IsExternal"),
				IsDefault:         GetBool(stm, "IsDefault"),
				IsForced:          GetBool(stm, "IsForced"),
				IsHearingImpaired: GetBool(stm, "IsHearingImpaired"),
			})
		}
	}
	chosenVideo := primaryVideo
	if chosenVideo == nil {
		chosenVideo = fallbackImageVideo
	}
	seenVideo := chosenVideo != nil
	if seenVideo {
		applyVideoStream(&source, chosenVideo)
	}
	if seenVideo || len(subs) > 0 {
		subs = NonNilSlice(subs)
		source.SubtitleStreams = &subs
	}
	return source, seenVideo
}

// PlaybackSourceFrom projects a MediaSourceInfo entry from POST /Items/{id}/PlaybackInfo,
// keeping video, audio, and subtitle stream details, default stream indexes, and
// transcode reasons while omitting any token-bearing TranscodingUrl.
func PlaybackSourceFrom(sm map[string]any) PlaybackSourceInfo {
	ms, _ := mediaSourceFrom(sm, "")
	out := PlaybackSourceInfo{
		ID:                         GetString(sm, "Id"),
		Name:                       GetString(sm, "Name"),
		Container:                  ms.Container,
		VideoType:                  GetString(sm, "VideoType"),
		Path:                       ms.Path,
		SizeBytes:                  GetInt64(sm, "Size"),
		SizeMB:                     ms.SizeMB,
		BitrateKbps:                ms.BitrateKbps,
		SupportsDirectPlay:         GetBool(sm, "SupportsDirectPlay"),
		SupportsDirectStream:       GetBool(sm, "SupportsDirectStream"),
		SupportsTranscoding:        GetBool(sm, "SupportsTranscoding"),
		TranscodingContainer:       GetString(sm, "TranscodingContainer"),
		VideoCodec:                 ms.VideoCodec,
		Resolution:                 ms.Resolution,
		VideoProfile:               ms.VideoProfile,
		VideoBitDepth:              ms.VideoBitDepth,
		VideoRange:                 ms.VideoRange,
		VideoRangeType:             ms.VideoRangeType,
		DvProfile:                  ms.DvProfile,
		DefaultAudioStreamIndex:    GetIntPtr(sm, "DefaultAudioStreamIndex"),
		DefaultSubtitleStreamIndex: GetIntPtr(sm, "DefaultSubtitleStreamIndex"),
		AudioStreams:               ms.AudioStreams,
		SubtitleStreams:            ms.SubtitleStreams,
	}
	for _, st := range ToSlice(sm["MediaStreams"]) {
		stm := ToMap(st)
		if stm != nil && GetString(stm, "Type") == "Video" && !isStillImageVideoCodec(GetString(stm, "Codec")) {
			out.VideoDisplayTitle = GetString(stm, "DisplayTitle")
			break
		}
	}
	reasons := ToStringSlice(sm["TranscodeReasons"])
	if tu := GetString(sm, "TranscodingUrl"); tu != "" {
		out.WillTranscode = true
		if len(reasons) == 0 {
			if u, err := url.Parse(tu); err == nil {
				for _, r := range strings.Split(u.Query().Get("TranscodeReasons"), ",") {
					if trimmed := strings.TrimSpace(r); trimmed != "" {
						reasons = append(reasons, trimmed)
					}
				}
			}
		}
	}
	if len(reasons) > 0 {
		out.TranscodeReasons = reasons
	}
	out.ClientNeeds = formatPlaybackClientNeeds(out)
	return out
}

func formatPlaybackClientNeeds(s PlaybackSourceInfo) string {
	var parts []string
	if s.Container != "" {
		parts = append(parts, s.Container)
	}
	if s.VideoCodec != "" {
		v := s.VideoCodec
		if s.VideoProfile != "" {
			v += " " + s.VideoProfile
		}
		if s.Resolution != "" {
			v += " " + s.Resolution
		}
		if s.DvProfile != nil {
			v += fmt.Sprintf(" DV-P%d", *s.DvProfile)
		} else if s.VideoRangeType != "" && !strings.EqualFold(s.VideoRangeType, "SDR") {
			v += " " + s.VideoRangeType
		}
		parts = append(parts, v)
	}
	if len(s.AudioStreams) > 0 {
		a := s.AudioStreams[0]
		if s.DefaultAudioStreamIndex != nil {
			for _, st := range s.AudioStreams {
				if st.Index == *s.DefaultAudioStreamIndex {
					a = st
					break
				}
			}
		}
		ap := a.Codec
		if a.Channels > 0 {
			ap += fmt.Sprintf(" %dch", a.Channels)
		}
		if ap != "" {
			parts = append(parts, ap)
		}
	}
	if s.BitrateKbps > 0 {
		parts = append(parts, fmt.Sprintf("%d kbps", s.BitrateKbps))
	}
	return strings.Join(parts, ", ")
}

// RemoteTrailersFrom extracts remote trailer links (such as YouTube URLs) from
// BaseItemDto.RemoteTrailers, skipping entries with no URL. It never returns nil.
func RemoteTrailersFrom(m map[string]any) []RemoteTrailerInfo {
	raw := ToSlice(m["RemoteTrailers"])
	out := make([]RemoteTrailerInfo, 0, len(raw))
	for _, r := range raw {
		rm := ToMap(r)
		if rm == nil {
			continue
		}
		u := strings.TrimSpace(GetString(rm, "Url"))
		if u == "" {
			continue
		}
		out = append(out, RemoteTrailerInfo{
			Name: strings.TrimSpace(GetString(rm, "Name")),
			URL:  u,
		})
	}
	return out
}
