package jellyfin

// Typed tool output structs. Counts and active action lists are always present
// (even when 0 or []), while inactive action pointer fields are omitted.

type MediaItem struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Type              string   `json:"type"`
	Year              int      `json:"year,omitempty"`
	Overview          string   `json:"overview,omitempty"`
	Genres            []string `json:"genres,omitempty" jsonschema:"Item genres (populated on multi-genre browse queries)"`
	CommunityRating   float64  `json:"community_rating,omitempty"`
	CriticRating      float64  `json:"critic_rating,omitempty"`
	OfficialRating    string   `json:"official_rating,omitempty"`
	Status            string   `json:"status,omitempty" jsonschema:"Series airing status (Continuing or Ended)"`
	LocationType      string   `json:"location_type,omitempty" jsonschema:"Virtual when an episode is a missing placeholder not on disk"`
	RuntimeMinutes    int64    `json:"runtime_minutes,omitempty"`
	Duration          string   `json:"duration,omitempty" jsonschema:"Exact length of a music track or album as m:ss; given instead of runtime_minutes"`
	Artists           []string `json:"artists,omitempty" jsonschema:"Performers of a track or album"`
	AlbumArtist       string   `json:"album_artist,omitempty" jsonschema:"Given when it differs from artists, as on a compilation"`
	Album             string   `json:"album,omitempty"`
	HasLyrics         *bool    `json:"has_lyrics,omitempty" jsonschema:"Whether Jellyfin has saved lyrics for this audio track"`
	Resolution        string   `json:"resolution,omitempty"`
	Played            bool     `json:"played,omitempty"`
	PlayCount         *int     `json:"play_count,omitempty" jsonschema:"Per-user play count (populated on resume and when sort_by=PlayCount)"`
	UnplayedCount     *int     `json:"unplayed_count,omitempty" jsonschema:"Unplayed episode count on Series or Season rows"`
	Progress          string   `json:"progress,omitempty" jsonschema:"Saved resume percentage"`
	Position          string   `json:"position,omitempty" jsonschema:"Saved resume position as h:mm:ss (populated on resume)"`
	PositionSeconds   *int64   `json:"position_seconds,omitempty" jsonschema:"Saved resume position in whole seconds (populated on resume)"`
	RemainingMinutes  *int64   `json:"remaining_minutes,omitempty" jsonschema:"Remaining runtime in whole minutes (populated on resume when runtime is known)"`
	User              string   `json:"user,omitempty" jsonschema:"Username when resume is queried with user_id=all"`
	Favorite          bool     `json:"favorite,omitempty"`
	Liked             *bool    `json:"liked,omitempty" jsonschema:"Thumbs-up/down flag when rated (true=liked, false=disliked)"`
	SeriesID          string   `json:"series_id,omitempty"`
	SeasonID          string   `json:"season_id,omitempty"`
	SeriesName        string   `json:"series_name,omitempty"`
	NextUpState       string   `json:"next_up_state,omitempty" jsonschema:"Episode queue state on next_up: in_progress, rewatch, or unstarted"`
	EpisodeCode       string   `json:"episode_code,omitempty" jsonschema:"Formatted season and episode code such as S01E03"`
	IndexNumber       *int     `json:"index_number,omitempty" jsonschema:"Episode or season number"`
	ParentIndexNumber *int     `json:"parent_index_number,omitempty" jsonschema:"Season number"`
	LastPlayed        string   `json:"last_played,omitempty"`
	DateAdded         string   `json:"date_added,omitempty"`
	PremiereDate      string   `json:"premiere_date,omitempty"`
	StartTime         string   `json:"start_time,omitempty"`
	EndTime           string   `json:"end_time,omitempty"`
	ChannelName       string   `json:"channel_name,omitempty"`
	MatchingEpisodes  int      `json:"matching_episodes,omitempty" jsonschema:"Matching episodes (group_by_series)"`
	TotalEpisodes     int      `json:"total_episodes,omitempty" jsonschema:"Total episodes on disk (group_by_series)"`
	ChildCount        *int     `json:"child_count,omitempty" jsonschema:"Child item count for collections and folders"`
	ExtraType         string   `json:"extra_type,omitempty" jsonschema:"Jellyfin ExtraType such as DeletedScene, Featurette, BehindTheScenes, Interview, Clip, or Trailer"`
}

type ItemListOutput struct {
	ActionScope       string      `json:"action_scope,omitempty" jsonschema:"User, library, type, and paging/cap scope covered by this result"`
	TotalCount        int         `json:"total_count"`
	TotalIsLowerBound bool        `json:"total_is_lower_bound,omitempty" jsonschema:"True when total_count is a lower bound (minimum) rather than the exact server total"`
	Shown             int         `json:"shown"`
	NextStartIndex    *int        `json:"next_start_index,omitempty"`
	UndatedCount      int         `json:"undated_count,omitempty"`
	Items             []MediaItem `json:"items"`
	Notes             []string    `json:"notes,omitempty"`
}

// --- Libraries ---

type LibraryInfo struct {
	Name            string   `json:"name" jsonschema:"Library display name"`
	CollectionType  string   `json:"collection_type" jsonschema:"Jellyfin library type: movies, tvshows, music, musicvideos, homevideos, books, boxsets, or mixed"`
	ItemID          string   `json:"item_id" jsonschema:"CollectionFolder item ID accepted as parent_id in search, browse, recommendations, and analytics"`
	Paths           []string `json:"paths,omitempty" jsonschema:"Configured server filesystem folder paths (included on administrator VirtualFolders reads; omitted on per-user /UserViews reads)"`
	Enabled         bool     `json:"enabled" jsonschema:"Whether the library is enabled"`
	RefreshStatus   string   `json:"refresh_status,omitempty" jsonschema:"Library scan status on VirtualFolders reads, such as Idle, Queued, or Active (omitted on /UserViews reads)"`
	RefreshProgress *float64 `json:"refresh_progress,omitempty" jsonschema:"Library scan completion percentage (0-100), present only while a scan is queued or running"`
}

type LibraryListOutput struct {
	ActionScope string        `json:"action_scope,omitempty" jsonschema:"Server-wide or per-user visibility scope covered by this library list"`
	User        string        `json:"user,omitempty" jsonschema:"Username or user ID when listing libraries visible to a specific account"`
	Count       int           `json:"count" jsonschema:"Number of libraries returned (not media item counts; use jellyfin_analytics for item counts and disk sizes)"`
	Libraries   []LibraryInfo `json:"libraries" jsonschema:"Configured or user-visible media libraries"`
	Notes       []string      `json:"notes,omitempty" jsonschema:"Notes on library types (such as boxsets) or per-user /UserViews visibility"`
}

// --- Sessions ---

type NowPlayingInfo struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Type              string   `json:"type"`
	Year              int      `json:"year,omitempty"`
	RuntimeMinutes    int64    `json:"runtime_minutes,omitempty"`
	Duration          string   `json:"duration,omitempty" jsonschema:"Exact length of a music track or album as m:ss; given instead of runtime_minutes"`
	SeriesName        string   `json:"series_name,omitempty"`
	ParentIndexNumber int      `json:"parent_index_number,omitempty" jsonschema:"Season number for episodes, or disc number for tracks"`
	IndexNumber       int      `json:"index_number,omitempty" jsonschema:"Episode or track number"`
	Artists           []string `json:"artists,omitempty"`
	Album             string   `json:"album,omitempty"`
}

type PlayStateInfo struct {
	PlayMethod          string `json:"play_method,omitempty" jsonschema:"DirectPlay, DirectStream, or Transcode (check transcoding_info for remux)"`
	IsPaused            bool   `json:"is_paused"`
	IsMuted             bool   `json:"is_muted"`
	CanSeek             bool   `json:"can_seek"`
	Position            string `json:"position,omitempty" jsonschema:"Playback position as m:ss or h:mm:ss when an item is loaded"`
	Runtime             string `json:"runtime,omitempty" jsonschema:"Loaded item runtime as m:ss or h:mm:ss when known"`
	PositionSeconds     int64  `json:"position_seconds,omitempty"`
	PositionTicks       int64  `json:"position_ticks,omitempty" jsonschema:"Playback position in ticks (10,000,000 ticks per second)"`
	Volume              *int   `json:"volume" jsonschema:"Client app volume (0-100), or null when not reported by the client"`
	AudioStreamIndex    *int   `json:"audio_stream_index,omitempty" jsonschema:"Active audio stream index when reported"`
	AudioStream         string `json:"audio_stream,omitempty" jsonschema:"Active audio track language or title when reported"`
	SubtitleStreamIndex *int   `json:"subtitle_stream_index,omitempty" jsonschema:"Active subtitle stream index when reported (-1 when subtitles are off)"`
	SubtitleStream      string `json:"subtitle_stream,omitempty" jsonschema:"Active subtitle track language or title, or off when SubtitleStreamIndex is -1"`
	RepeatMode          string `json:"repeat_mode,omitempty"`
}

type TranscodingInfo struct {
	VideoCodec        string   `json:"video_codec,omitempty"`
	AudioCodec        string   `json:"audio_codec,omitempty"`
	Container         string   `json:"container,omitempty"`
	BitrateKbps       int64    `json:"bitrate_kbps,omitempty"`
	IsVideoDirect     bool     `json:"is_video_direct"`
	IsAudioDirect     bool     `json:"is_audio_direct"`
	HardwareAccel     string   `json:"hw_accel,omitempty" jsonschema:"Hardware acceleration type (such as vaapi, nvenc, qsv, or software when video transcodes on CPU)"`
	Resolution        string   `json:"resolution,omitempty"`
	Framerate         float64  `json:"framerate,omitempty"`
	CompletionPercent float64  `json:"completion_percent,omitempty"`
	AudioChannels     int      `json:"audio_channels,omitempty"`
	TranscodeReasons  []string `json:"transcode_reasons,omitempty"`
}

type NowViewingInfo struct {
	ID         string `json:"id,omitempty"`
	Name       string `json:"name,omitempty"`
	Type       string `json:"type,omitempty"`
	SeriesName string `json:"series_name,omitempty"`
}

type SessionInfo struct {
	SessionID             string           `json:"session_id"`
	User                  string           `json:"user"`
	AdditionalUsers       []string         `json:"additional_users,omitempty"`
	Client                string           `json:"client"`
	AppVersion            string           `json:"app_version,omitempty"`
	DeviceName            string           `json:"device_name"`
	DeviceID              string           `json:"device_id,omitempty"`
	DeviceType            string           `json:"device_type,omitempty"`
	RemoteIP              string           `json:"remote_ip,omitempty"`
	IsActive              *bool            `json:"is_active,omitempty"`
	SupportsMediaControl  bool             `json:"supports_media_control"`
	SupportsRemoteControl *bool            `json:"supports_remote_control,omitempty"`
	SupportedCommands     []string         `json:"supported_commands,omitempty"`
	LastActivity          string           `json:"last_activity"`
	Status                string           `json:"status" jsonschema:"playing, paused, or connected (idle client with nothing playing)"`
	NowPlaying            *NowPlayingInfo  `json:"now_playing,omitempty"`
	NowViewing            *NowViewingInfo  `json:"now_viewing,omitempty" jsonschema:"Item currently open in the client UI when reported by the client"`
	QueueLength           *int             `json:"queue_length,omitempty" jsonschema:"Length of NowPlayingQueue when reported by the client"`
	QueueItemIDs          []string         `json:"queue_item_ids,omitempty" jsonschema:"Up to the first 10 item IDs in NowPlayingQueue when non-empty"`
	PlayState             *PlayStateInfo   `json:"play_state,omitempty"`
	TranscodingInfo       *TranscodingInfo `json:"transcoding_info,omitempty"`
}

type SessionsOutput struct {
	ActionScope string         `json:"action_scope,omitempty" jsonschema:"User, window, sort order, and Continue Watching scope covered by this result"`
	User        string         `json:"user,omitempty" jsonschema:"Account (or 'all' across household accounts) covered by this result"`
	TotalCount  *int           `json:"total_count,omitempty"`
	Shown       *int           `json:"shown,omitempty"`
	Sessions    *[]SessionInfo `json:"sessions,omitempty"`
	Resume      *[]MediaItem   `json:"resume,omitempty"`
	Notes       []string       `json:"notes,omitempty"`
}

type PlaybackItemSummary struct {
	ID         string `json:"id"`
	Name       string `json:"name,omitempty"`
	Type       string `json:"type,omitempty"`
	SeriesName string `json:"series_name,omitempty"`
}

type PlaybackCommandOutput struct {
	Action            string                `json:"action"`
	SessionID         string                `json:"session_id"`
	DeviceName        string                `json:"device_name,omitempty"`
	Client            string                `json:"client,omitempty"`
	User              string                `json:"user,omitempty"`
	Status            string                `json:"status" jsonschema:"Command relay status, such as relayed, queued_next, or queued_last"`
	Summary           string                `json:"summary"`
	Items             []PlaybackItemSummary `json:"items,omitempty"`
	ContainerExpanded bool                  `json:"container_expanded,omitempty" jsonschema:"True when an item ID is a container expanded into child items by Jellyfin"`
	InterruptedItem   string                `json:"interrupted_item,omitempty" jsonschema:"Active item and position interrupted by PlayNow, Stop, or GoHome"`
	Position          string                `json:"position,omitempty" jsonschema:"Formatted target position as m:ss or h:mm:ss for Seek"`
	SeekTicks         *int64                `json:"seek_position_ticks,omitempty"`
	Volume            *int                  `json:"volume,omitempty"`
	PreviousVolume    *int                  `json:"previous_volume,omitempty"`
	PreviousMuted     *bool                 `json:"previous_muted,omitempty"`
	Notes             []string              `json:"notes,omitempty"`
}

// --- TV Shows ---

type SeasonInfo struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	SeasonNumber  int      `json:"season_number"`
	EpisodeCount  int      `json:"episode_count"`
	Missing       bool     `json:"missing,omitempty" jsonschema:"True when Jellyfin marks this season as a Virtual placeholder"`
	Played        *bool    `json:"played,omitempty" jsonschema:"Whether the user has finished every episode in this season"`
	UnplayedCount *int     `json:"unplayed_count,omitempty" jsonschema:"Unplayed episode count in this season for the user"`
	PlayedPercent *float64 `json:"played_percent,omitempty" jsonschema:"Percentage of this season watched by the user"`
}

type SeriesRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type EpisodeInfo struct {
	ID                string  `json:"id"`
	Name              string  `json:"name"`
	SeasonNumber      int     `json:"season_number"`
	EpisodeNumber     *int    `json:"episode_number,omitempty"`
	EpisodeNumberEnd  *int    `json:"episode_number_end,omitempty" jsonschema:"Ending episode number on multi-episode files"`
	EpisodeCode       string  `json:"episode_code,omitempty" jsonschema:"Formatted season and episode code such as S01E03"`
	AirsBeforeSeason  *int    `json:"airs_before_season,omitempty"`
	AirsBeforeEpisode *int    `json:"airs_before_episode,omitempty"`
	AirsAfterSeason   *int    `json:"airs_after_season,omitempty"`
	Missing           bool    `json:"missing,omitempty" jsonschema:"True when Jellyfin marks this episode as a Virtual placeholder"`
	Overview          string  `json:"overview,omitempty"`
	CommunityRating   float64 `json:"community_rating,omitempty"`
	RuntimeMinutes    int64   `json:"runtime_minutes,omitempty"`
	Played            bool    `json:"played"`
	Favorite          bool    `json:"favorite,omitempty"`
	Progress          string  `json:"progress,omitempty"`
	Position          string  `json:"position,omitempty" jsonschema:"Saved resume position as m:ss or h:mm:ss when partially watched"`
	LastPlayed        string  `json:"last_played,omitempty" jsonschema:"Last played timestamp in server local timezone"`
	PremiereDate      string  `json:"premiere_date,omitempty"`
}

type TVShowsOutput struct {
	ActionScope    string         `json:"action_scope,omitempty" jsonschema:"Series, library, filter, and paging scope covered by this result"`
	Series         *SeriesRef     `json:"series,omitempty" jsonschema:"Resolved series ID and name when series_id is provided"`
	TotalCount     *int           `json:"total_count,omitempty"`
	Shown          *int           `json:"shown,omitempty"`
	NextStartIndex *int           `json:"next_start_index,omitempty"`
	Seasons        *[]SeasonInfo  `json:"seasons,omitempty"`
	Episodes       *[]EpisodeInfo `json:"episodes,omitempty"`
	NextUp         *[]MediaItem   `json:"next_up,omitempty"`
	Notes          []string       `json:"notes,omitempty"`
}

// --- Recommendations ---

type RecommendationCategory struct {
	Type             string      `json:"recommendation_type"`
	BaselineItemName string      `json:"baseline_item_name,omitempty" jsonschema:"Watched or liked movie, director, or actor this group is based on"`
	CategoryID       string      `json:"category_id,omitempty" jsonschema:"Jellyfin ID of the baseline movie, director, or actor"`
	Reason           string      `json:"reason,omitempty" jsonschema:"Plain-language recommendation basis returned by Jellyfin"`
	Items            []MediaItem `json:"items"`
}

type RecommendationsOutput struct {
	ActionScope    string                    `json:"action_scope,omitempty" jsonschema:"User, library, filter, and count scope covered by this result"`
	Notes          []string                  `json:"notes,omitempty"`
	TotalCount     *int                      `json:"total_count,omitempty"`
	NextStartIndex *int                      `json:"next_start_index,omitempty"`
	Items          *[]MediaItem              `json:"items,omitempty"`
	Categories     *[]RecommendationCategory `json:"categories,omitempty"`
}

// --- Detailed Item ---

type PersonInfo struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
	Type string `json:"type"`
	Role string `json:"role,omitempty"`
}

type ChapterInfo struct {
	Name       string `json:"name"`
	Start      string `json:"start"`
	StartTicks int64  `json:"start_ticks"`
}

type CollectionRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type RemoteTrailerInfo struct {
	Name string `json:"name,omitempty"`
	URL  string `json:"url"`
}

type UserDataInfo struct {
	User             string  `json:"user,omitempty" jsonschema:"Username whose watch state is shown"`
	Played           bool    `json:"played"`
	Favorite         bool    `json:"favorite"`
	PlayCount        int     `json:"play_count,omitempty"`
	PlayedPercentage float64 `json:"played_percentage,omitempty"`
	ResumePosition   string  `json:"resume_position,omitempty" jsonschema:"Saved playback position as h:mm:ss, or none when at 0"`
	ResumeTicks      *int64  `json:"resume_ticks,omitempty" jsonschema:"Saved playback position in 100ns ticks (0 when no resume point is saved)"`
	LastPlayed       string  `json:"last_played,omitempty"`
}

type AudioStreamInfo struct {
	Index         int    `json:"index"`
	Codec         string `json:"codec"`
	Profile       string `json:"profile,omitempty"`
	Channels      int    `json:"channels,omitempty"`
	ChannelLayout string `json:"channel_layout,omitempty"`
	SpatialFormat string `json:"spatial_format,omitempty"`
	BitrateKbps   int64  `json:"bitrate_kbps,omitempty"`
	Language      string `json:"language,omitempty"`
	Title         string `json:"title,omitempty"`
	DisplayTitle  string `json:"display_title,omitempty"`
	IsDefault     bool   `json:"is_default,omitempty"`
}

type SubtitleStreamInfo struct {
	Index             int    `json:"index"`
	Codec             string `json:"codec"`
	Language          string `json:"language,omitempty"`
	Title             string `json:"title,omitempty"`
	DisplayTitle      string `json:"display_title,omitempty"`
	IsExternal        bool   `json:"is_external,omitempty"`
	IsDefault         bool   `json:"is_default,omitempty"`
	IsForced          bool   `json:"is_forced,omitempty"`
	IsHearingImpaired bool   `json:"is_hearing_impaired,omitempty"`
}

type MediaSourceInfo struct {
	ID               string                `json:"id,omitempty"`
	Name             string                `json:"name,omitempty"`
	IsDefault        bool                  `json:"is_default,omitempty"`
	Container        string                `json:"container"`
	Path             string                `json:"path,omitempty"`
	BitrateKbps      int64                 `json:"bitrate_kbps,omitempty" jsonschema:"Overall container bitrate in kbps"`
	SizeMB           int64                 `json:"size_mb,omitempty"`
	VideoCodec       string                `json:"video_codec,omitempty"`
	VideoBitrateKbps int64                 `json:"video_bitrate_kbps,omitempty"`
	Resolution       string                `json:"resolution,omitempty"`
	VideoProfile     string                `json:"video_profile,omitempty"`
	VideoBitDepth    int                   `json:"video_bit_depth,omitempty"`
	VideoRange       string                `json:"video_range,omitempty"`
	VideoRangeType   string                `json:"video_range_type,omitempty"`
	DvProfile        *int                  `json:"dv_profile,omitempty"`
	AudioStreams     []AudioStreamInfo     `json:"audio_streams,omitempty"`
	SubtitleStreams  *[]SubtitleStreamInfo `json:"subtitle_streams,omitempty"`
}

type PlaybackSourceInfo struct {
	ID                         string                `json:"id"`
	Name                       string                `json:"name,omitempty"`
	Container                  string                `json:"container,omitempty"`
	VideoType                  string                `json:"video_type,omitempty"`
	Path                       string                `json:"path,omitempty"`
	SizeBytes                  int64                 `json:"size_bytes,omitempty"`
	SizeMB                     int64                 `json:"size_mb,omitempty"`
	BitrateKbps                int64                 `json:"bitrate_kbps,omitempty"`
	SupportsDirectPlay         bool                  `json:"supports_direct_play"`
	SupportsDirectStream       bool                  `json:"supports_direct_stream"`
	SupportsTranscoding        bool                  `json:"supports_transcoding"`
	WillTranscode              bool                  `json:"will_transcode,omitempty"`
	TranscodingContainer       string                `json:"transcoding_container,omitempty"`
	TranscodeReasons           []string              `json:"transcode_reasons,omitempty"`
	ClientNeeds                string                `json:"client_needs,omitempty" jsonschema:"Concise codec, resolution, HDR, audio, and bitrate requirements a client device needs for direct play"`
	VideoCodec                 string                `json:"video_codec,omitempty"`
	VideoDisplayTitle          string                `json:"video_display_title,omitempty"`
	Resolution                 string                `json:"resolution,omitempty"`
	VideoProfile               string                `json:"video_profile,omitempty"`
	VideoBitDepth              int                   `json:"video_bit_depth,omitempty"`
	VideoRange                 string                `json:"video_range,omitempty"`
	VideoRangeType             string                `json:"video_range_type,omitempty"`
	DvProfile                  *int                  `json:"dv_profile,omitempty"`
	DefaultAudioStreamIndex    *int                  `json:"default_audio_stream_index,omitempty"`
	DefaultSubtitleStreamIndex *int                  `json:"default_subtitle_stream_index,omitempty"`
	AudioStreams               []AudioStreamInfo     `json:"audio_streams,omitempty"`
	SubtitleStreams            *[]SubtitleStreamInfo `json:"subtitle_streams,omitempty"`
}

type DetailedItemOutput struct {
	ID                    string              `json:"id"`
	Name                  string              `json:"name"`
	OriginalTitle         string              `json:"original_title,omitempty"`
	Type                  string              `json:"type"`
	Year                  int                 `json:"year,omitempty"`
	Overview              string              `json:"overview,omitempty"`
	LibraryName           string              `json:"library_name,omitempty"`
	LibraryID             string              `json:"library_id,omitempty"`
	ParentID              string              `json:"parent_id,omitempty"`
	SeriesID              string              `json:"series_id,omitempty"`
	SeasonID              string              `json:"season_id,omitempty"`
	CommunityRating       float64             `json:"community_rating,omitempty"`
	OfficialRating        string              `json:"official_rating,omitempty"`
	CriticRating          float64             `json:"critic_rating,omitempty"`
	RuntimeMinutes        int64               `json:"runtime_minutes,omitempty"`
	Duration              string              `json:"duration,omitempty" jsonschema:"Exact length of a music track or album as m:ss; given instead of runtime_minutes"`
	AlbumArtist           string              `json:"album_artist,omitempty"`
	DateAdded             string              `json:"date_added,omitempty"`
	PremiereDate          string              `json:"premiere_date,omitempty"`
	EndDate               string              `json:"end_date,omitempty"`
	OriginalLanguage      string              `json:"original_language,omitempty"`
	Taglines              []string            `json:"taglines,omitempty"`
	Genres                []string            `json:"genres"`
	Tags                  []string            `json:"tags"`
	Studios               []string            `json:"studios"`
	LockData              *bool               `json:"lock_data,omitempty" jsonschema:"True when all metadata on this item is locked against refreshes"`
	LockedFields          []string            `json:"locked_fields" jsonschema:"Per-field metadata refresh locks (Cast, Genres, ProductionLocations, Studios, Tags, Name, Overview, Runtime, OfficialRating)"`
	PeopleTotal           int                 `json:"people_total,omitempty"`
	PeopleTruncated       *bool               `json:"people_truncated,omitempty"`
	People                []PersonInfo        `json:"people,omitempty"`
	ProviderIDs           *map[string]string  `json:"provider_ids,omitempty"`
	ExternalURLs          *map[string]string  `json:"external_urls,omitempty"`
	LocalTrailerCount     *int                `json:"local_trailer_count,omitempty"`
	RemoteTrailers        []RemoteTrailerInfo `json:"remote_trailers,omitempty"`
	UserData              *UserDataInfo       `json:"user_data,omitempty"`
	FilePath              string              `json:"file_path,omitempty"`
	MediaSources          []MediaSourceInfo   `json:"media_sources,omitempty"`
	Chapters              []ChapterInfo       `json:"chapters,omitempty"`
	IncludedInCollections *[]CollectionRef    `json:"included_in_collections,omitempty"`
	Artists               []string            `json:"artists,omitempty"`
	Album                 string              `json:"album,omitempty"`
	Status                string              `json:"status,omitempty"`
	HasSubtitles          *bool               `json:"has_subtitles,omitempty"`
	HasLyrics             *bool               `json:"has_lyrics,omitempty"`
	ChildCount            int                 `json:"child_count,omitempty"`
	RecursiveItemCount    int                 `json:"recursive_item_count,omitempty"`
	SeriesName            string              `json:"series_name,omitempty"`
	IndexNumber           *int                `json:"index_number,omitempty"`
	ParentIndexNumber     *int                `json:"parent_index_number,omitempty"`
	Notes                 []string            `json:"notes,omitempty"`
}

// --- Item Extras ---

type MediaSegmentInfo struct {
	Type            string `json:"type"`
	Start           string `json:"start" jsonschema:"Segment start formatted as h:mm:ss"`
	End             string `json:"end" jsonschema:"Segment end formatted as h:mm:ss"`
	DurationSeconds int64  `json:"duration_seconds"`
	StartTicks      int64  `json:"start_ticks"`
	EndTicks        int64  `json:"end_ticks"`
}

type DownloadVersionInfo struct {
	ID         string `json:"id,omitempty"`
	Name       string `json:"name,omitempty"`
	Container  string `json:"container,omitempty"`
	Resolution string `json:"resolution,omitempty"`
	VideoCodec string `json:"video_codec,omitempty"`
	Path       string `json:"path,omitempty"`
	SizeBytes  int64  `json:"size_bytes,omitempty"`
	Size       string `json:"size,omitempty"`
	IsPrimary  bool   `json:"is_primary,omitempty"`
}

type ItemExtrasOutput struct {
	ActionScope               string                 `json:"action_scope,omitempty" jsonschema:"Action, user, parameter, and count scope covered by this result"`
	VerdictNote               string                 `json:"verdict_note,omitempty"`
	EvaluatedForUser          string                 `json:"evaluated_for_user,omitempty"`
	EvaluatedForUserID        string                 `json:"evaluated_for_user_id,omitempty"`
	ClientProfileEvaluated    *bool                  `json:"client_profile_evaluated,omitempty"`
	TranscodeReasonsEvaluated *bool                  `json:"transcode_reasons_evaluated,omitempty"`
	TranscodeReasons          string                 `json:"transcode_reasons,omitempty"`
	ScopeNote                 string                 `json:"scope_note,omitempty"`
	Sources                   *[]PlaybackSourceInfo  `json:"sources,omitempty"`
	Items                     *[]MediaItem           `json:"items,omitempty"`
	OwnerID                   string                 `json:"owner_id,omitempty" jsonschema:"Owner item ID when theme media is inherited from a parent container"`
	LocalCount                *int                   `json:"local_count,omitempty"`
	RemoteCount               *int                   `json:"remote_count,omitempty"`
	LocalTrailers             *[]MediaItem           `json:"local_trailers,omitempty"`
	RemoteTrailers            *[]RemoteTrailerInfo   `json:"remote_trailers,omitempty"`
	Segments                  *[]MediaSegmentInfo    `json:"segments,omitempty"`
	Name                      string                 `json:"name,omitempty"`
	Type                      string                 `json:"type,omitempty"`
	WebPage                   string                 `json:"web_page,omitempty"`
	CanDownload               *bool                  `json:"can_download,omitempty"`
	VersionCount              *int                   `json:"version_count,omitempty"`
	Versions                  *[]DownloadVersionInfo `json:"versions,omitempty"`
	FilePath                  string                 `json:"file_path,omitempty"`
	FileSizeBytes             int64                  `json:"file_size_bytes,omitempty"`
	FileSize                  string                 `json:"file_size,omitempty"`
	VersionNote               string                 `json:"version_note,omitempty"`
	Note                      string                 `json:"note,omitempty"`
	Notes                     []string               `json:"notes,omitempty"`
}

// --- Music ---

type MusicListItem struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Type       string   `json:"type"`
	Genres     []string `json:"genres,omitempty"`
	SongCount  *int     `json:"song_count,omitempty"`
	AlbumCount *int     `json:"album_count,omitempty"`
	Favorite   bool     `json:"favorite,omitempty"`
}

type MusicOutput struct {
	Action          string           `json:"action,omitempty"`
	ActionScope     string           `json:"action_scope,omitempty"`
	User            string           `json:"user,omitempty"`
	Library         string           `json:"library,omitempty"`
	TotalCount      *int             `json:"total_count,omitempty"`
	Shown           *int             `json:"shown,omitempty"`
	NextStartIndex  *int             `json:"next_start_index,omitempty"`
	TotalDuration   string           `json:"total_duration,omitempty"`
	DistinctArtists []string         `json:"distinct_artists,omitempty"`
	Artists         *[]MusicListItem `json:"artists,omitempty"`
	Genres          *[]MusicListItem `json:"genres,omitempty"`
	MixTracks       *[]MediaItem     `json:"mix_tracks,omitempty"`
	Notes           []string         `json:"notes,omitempty"`
}

// --- Playlists ---

type PlaylistSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ItemCount   int    `json:"item_count"`
	MediaType   string `json:"media_type,omitempty"`
	DateCreated string `json:"date_created,omitempty"`
	Duration    string `json:"duration,omitempty"`
	CanEdit     *bool  `json:"can_edit,omitempty"`
}

type PlaylistItemEntry struct {
	Position int    `json:"position"`
	EntryID  string `json:"entry_id,omitempty"`
	MediaItem
}

type PlaylistsOutput struct {
	Action         string               `json:"action,omitempty"`
	Status         string               `json:"status,omitempty"`
	ActionScope    string               `json:"action_scope,omitempty"`
	PlaylistID     string               `json:"playlist_id,omitempty"`
	PlaylistName   string               `json:"playlist_name,omitempty"`
	User           string               `json:"user,omitempty"`
	TotalCount     *int                 `json:"total_count,omitempty"`
	Shown          *int                 `json:"shown,omitempty"`
	NextStartIndex *int                 `json:"next_start_index,omitempty"`
	TotalRuntime   string               `json:"total_runtime,omitempty"`
	Playlists      *[]PlaylistSummary   `json:"playlists,omitempty"`
	Items          *[]PlaylistItemEntry `json:"items,omitempty"`
	Message        string               `json:"message,omitempty"`
	Notes          []string             `json:"notes,omitempty"`
}

// --- Images ---

type ImageSlotEntry struct {
	Slot           string `json:"slot"`
	ImageType      string `json:"image_type"`
	SlotIndex      int    `json:"slot_index"`
	ImageIndex     *int   `json:"image_index,omitempty"`
	Width          *int   `json:"width"`
	Height         *int   `json:"height"`
	Size           int64  `json:"size,omitempty"`
	SizeHuman      string `json:"size_human,omitempty"`
	ServerFilePath string `json:"server_file_path,omitempty"`
	ImageTag       string `json:"image_tag,omitempty"`
	BlurHash       string `json:"blur_hash,omitempty"`
}

type RemoteImageProviderInfo struct {
	Name            string   `json:"name"`
	SupportedImages []string `json:"supported_images"`
}

type RemoteImageCandidate struct {
	URL             string   `json:"url"`
	ThumbnailURL    string   `json:"thumbnail_url,omitempty"`
	ProviderName    string   `json:"provider_name"`
	Type            string   `json:"type"`
	Width           *int     `json:"width"`
	Height          *int     `json:"height"`
	Language        string   `json:"language"`
	CommunityRating *float64 `json:"community_rating,omitempty"`
	VoteCount       *int     `json:"vote_count,omitempty"`
	RatingType      string   `json:"rating_type,omitempty"`
}

type ImagesOutput struct {
	Action              string                     `json:"action,omitempty"`
	Status              string                     `json:"status,omitempty"`
	ActionScope         string                     `json:"action_scope,omitempty"`
	ItemID              string                     `json:"item_id,omitempty"`
	ImageType           string                     `json:"image_type,omitempty"`
	Type                string                     `json:"type,omitempty"`
	SlotIndex           *int                       `json:"slot_index,omitempty"`
	NewIndex            *int                       `json:"new_index,omitempty"`
	URL                 string                     `json:"url,omitempty"`
	MIME                string                     `json:"mime_type,omitempty"`
	SizeBytes           *int64                     `json:"size_bytes,omitempty"`
	IncludeAllLanguages *bool                      `json:"include_all_languages,omitempty"`
	LanguageScope       string                     `json:"language_scope,omitempty"`
	StartIndex          *int                       `json:"start_index,omitempty"`
	ReturnedCount       *int                       `json:"returned_count,omitempty"`
	TotalRecordCount    *int                       `json:"total_record_count,omitempty"`
	NextStartIndex      *int                       `json:"next_start_index,omitempty"`
	PagingNote          string                     `json:"paging_note,omitempty"`
	ProviderFilter      string                     `json:"provider_filter,omitempty"`
	Providers           []string                   `json:"providers,omitempty"`
	ProviderDetails     *[]RemoteImageProviderInfo `json:"provider_details,omitempty"`
	LanguagesInPage     map[string]int             `json:"languages_in_page,omitempty"`
	Slots               *[]ImageSlotEntry          `json:"slots,omitempty"`
	Images              *[]RemoteImageCandidate    `json:"images,omitempty"`
	Message             string                     `json:"message,omitempty"`
	Note                string                     `json:"note,omitempty"`
	Notes               []string                   `json:"notes,omitempty"`
}
