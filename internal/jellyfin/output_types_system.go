package jellyfin

// --- Live TV & DVR ---

type LiveTVProgramInfo struct {
	ID              string             `json:"id"`
	Name            string             `json:"name"`
	EpisodeTitle    string             `json:"episode_title,omitempty"`
	ChannelID       string             `json:"channel_id,omitempty"`
	ChannelNumber   string             `json:"channel_number,omitempty"`
	ChannelName     string             `json:"channel_name,omitempty"`
	StartTime       string             `json:"start_time,omitempty"`
	EndTime         string             `json:"end_time,omitempty"`
	RuntimeMinutes  int64              `json:"runtime_minutes,omitempty"`
	Overview        string             `json:"overview,omitempty"`
	Year            int                `json:"year,omitempty"`
	OfficialRating  string             `json:"official_rating,omitempty"`
	CommunityRating float64            `json:"community_rating,omitempty"`
	Genres          []string           `json:"genres,omitempty"`
	IsLive          bool               `json:"is_live,omitempty"`
	IsPremiere      bool               `json:"is_premiere,omitempty"`
	IsRepeat        bool               `json:"is_repeat"`
	IsMovie         bool               `json:"is_movie,omitempty"`
	IsSeries        bool               `json:"is_series,omitempty"`
	IsSports        bool               `json:"is_sports,omitempty"`
	IsNews          bool               `json:"is_news,omitempty"`
	IsKids          bool               `json:"is_kids,omitempty"`
	SeasonNumber    *int               `json:"season_number,omitempty"`
	EpisodeNumber   *int               `json:"episode_number,omitempty"`
	TimerID         string             `json:"timer_id,omitempty"`
	SeriesTimerID   string             `json:"series_timer_id,omitempty"`
	People          *[]PersonInfo      `json:"people,omitempty"`
	ExternalURLs    *map[string]string `json:"external_urls,omitempty"`
}

type LiveTVChannelInfo struct {
	ID             string             `json:"id"`
	Name           string             `json:"name"`
	Number         string             `json:"number,omitempty"`
	ChannelType    string             `json:"channel_type,omitempty"`
	ServiceName    string             `json:"service_name,omitempty"`
	Favorite       bool               `json:"favorite,omitempty"`
	CurrentProgram *LiveTVProgramInfo `json:"current_program,omitempty"`
	MediaSources   []MediaSourceInfo  `json:"media_sources,omitempty"`
}

type LiveTVRecordingInfo struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	SeriesName     string            `json:"series_name,omitempty"`
	EpisodeTitle   string            `json:"episode_title,omitempty"`
	ChannelID      string            `json:"channel_id,omitempty"`
	ChannelName    string            `json:"channel_name,omitempty"`
	Status         string            `json:"status,omitempty"`
	StartTime      string            `json:"start_time,omitempty"`
	EndTime        string            `json:"end_time,omitempty"`
	DateCreated    string            `json:"date_created,omitempty"`
	RuntimeMinutes int64             `json:"runtime_minutes,omitempty"`
	Overview       string            `json:"overview,omitempty"`
	Genres         []string          `json:"genres,omitempty"`
	IsMovie        bool              `json:"is_movie,omitempty"`
	IsSeries       bool              `json:"is_series,omitempty"`
	IsNews         bool              `json:"is_news,omitempty"`
	IsSports       bool              `json:"is_sports,omitempty"`
	IsKids         bool              `json:"is_kids,omitempty"`
	Played         bool              `json:"played"`
	Favorite       bool              `json:"favorite,omitempty"`
	Progress       string            `json:"progress,omitempty"`
	TimerID        string            `json:"timer_id,omitempty"`
	SeriesTimerID  string            `json:"series_timer_id,omitempty"`
	Path           string            `json:"path,omitempty"`
	SizeBytes      int64             `json:"size_bytes,omitempty"`
	SizeMB         float64           `json:"size_mb,omitempty"`
	VideoCodec     string            `json:"video_codec,omitempty"`
	AudioCodec     string            `json:"audio_codec,omitempty"`
	Resolution     string            `json:"resolution,omitempty"`
	MediaSources   []MediaSourceInfo `json:"media_sources,omitempty"`
}

type LiveTVTimerInfo struct {
	ID                    string `json:"id,omitempty"`
	Name                  string `json:"name"`
	EpisodeTitle          string `json:"episode_title,omitempty"`
	ProgramID             string `json:"program_id,omitempty"`
	ChannelID             string `json:"channel_id,omitempty"`
	ChannelNumber         string `json:"channel_number,omitempty"`
	ChannelName           string `json:"channel_name,omitempty"`
	SeriesTimerID         string `json:"series_timer_id,omitempty"`
	Status                string `json:"status,omitempty"`
	StartDate             string `json:"start_date,omitempty"`
	EndDate               string `json:"end_date,omitempty"`
	PrePaddingSeconds     int    `json:"pre_padding_seconds"`
	PostPaddingSeconds    int    `json:"post_padding_seconds"`
	IsPrePaddingRequired  bool   `json:"is_pre_padding_required,omitempty"`
	IsPostPaddingRequired bool   `json:"is_post_padding_required,omitempty"`
	Priority              int    `json:"priority"`
	KeepUntil             string `json:"keep_until,omitempty"`
}

type LiveTVSeriesTimerInfo struct {
	ID                    string   `json:"id,omitempty"`
	Name                  string   `json:"name"`
	ProgramID             string   `json:"program_id,omitempty"`
	ChannelID             string   `json:"channel_id,omitempty"`
	ChannelName           string   `json:"channel_name,omitempty"`
	RecordAnyTime         bool     `json:"record_any_time"`
	RecordAnyChannel      bool     `json:"record_any_channel"`
	RecordNewOnly         bool     `json:"record_new_only"`
	SkipEpisodesInLibrary bool     `json:"skip_episodes_in_library"`
	KeepUpTo              int      `json:"keep_up_to"`
	KeepUntil             string   `json:"keep_until,omitempty"`
	Priority              int      `json:"priority"`
	PrePaddingSeconds     int      `json:"pre_padding_seconds"`
	PostPaddingSeconds    int      `json:"post_padding_seconds"`
	IsPrePaddingRequired  bool     `json:"is_pre_padding_required,omitempty"`
	IsPostPaddingRequired bool     `json:"is_post_padding_required,omitempty"`
	Days                  []string `json:"days,omitempty"`
	DayPattern            string   `json:"day_pattern,omitempty"`
	StartDate             string   `json:"start_date,omitempty"`
	EndDate               string   `json:"end_date,omitempty"`
	DateCreated           string   `json:"date_created,omitempty"`
}

type LiveTVGuideInfo struct {
	StartDate string `json:"start_date"`
	EndDate   string `json:"end_date"`
}

type LiveTVServiceInfo struct {
	IsEnabled    bool             `json:"is_enabled"`
	EnabledUsers []string         `json:"enabled_users"`
	Services     []map[string]any `json:"services"`
}

type LiveTVTunersConfig struct {
	TunerHosts                               []map[string]any `json:"tuner_hosts"`
	ListingProviders                         []map[string]any `json:"listing_providers"`
	RecordingPath                            string           `json:"recording_path,omitempty"`
	MovieRecordingPath                       string           `json:"movie_recording_path,omitempty"`
	SeriesRecordingPath                      string           `json:"series_recording_path,omitempty"`
	PrePaddingSeconds                        int              `json:"pre_padding_seconds"`
	PostPaddingSeconds                       int              `json:"post_padding_seconds"`
	GuideDays                                *int             `json:"guide_days,omitempty"`
	EnableRecordingSubfolders                bool             `json:"enable_recording_subfolders"`
	EnableOriginalAudioWithEncodedRecordings bool             `json:"enable_original_audio_with_encoded_recordings"`
	SaveRecordingNFO                         bool             `json:"save_recording_nfo"`
	SaveRecordingImages                      bool             `json:"save_recording_images"`
	RecordingPostProcessor                   string           `json:"recording_post_processor,omitempty"`
	RecordingPostProcessorArguments          string           `json:"recording_post_processor_arguments,omitempty"`
	MediaLocationsCreated                    []string         `json:"media_locations_created,omitempty"`
}

type LiveTVOutput struct {
	Status           string                   `json:"status,omitempty"`
	ActionScope      string                   `json:"action_scope,omitempty"`
	EvaluatedForUser string                   `json:"evaluated_for_user,omitempty"`
	TotalCount       *int                     `json:"total_count,omitempty"`
	Shown            *int                     `json:"shown,omitempty"`
	NextStartIndex   *int                     `json:"next_start_index,omitempty"`
	Channels         *[]LiveTVChannelInfo     `json:"channels,omitempty"`
	Channel          *LiveTVChannelInfo       `json:"channel,omitempty"`
	Programs         *[]LiveTVProgramInfo     `json:"programs,omitempty"`
	Program          *LiveTVProgramInfo       `json:"program,omitempty"`
	GuideInfo        *LiveTVGuideInfo         `json:"guide_info,omitempty"`
	ServiceInfo      *LiveTVServiceInfo       `json:"service_info,omitempty"`
	TunersConfig     *LiveTVTunersConfig      `json:"tuners_config,omitempty"`
	Recordings       *[]LiveTVRecordingInfo   `json:"recordings,omitempty"`
	Recording        *LiveTVRecordingInfo     `json:"recording,omitempty"`
	RecordingFolders *[]MediaItem             `json:"recording_folders,omitempty"`
	Timers           *[]LiveTVTimerInfo       `json:"timers,omitempty"`
	Timer            *LiveTVTimerInfo         `json:"timer,omitempty"`
	SeriesTimers     *[]LiveTVSeriesTimerInfo `json:"series_timers,omitempty"`
	SeriesTimer      *LiveTVSeriesTimerInfo   `json:"series_timer,omitempty"`
	Message          string                   `json:"message,omitempty"`
	Notes            []string                 `json:"notes,omitempty"`
}

// --- Analytics ---

type TypeCount struct {
	Type  string `json:"type"`
	Count int    `json:"count"`
}

type TypeSize struct {
	Type         string  `json:"type"`
	Items        int     `json:"items,omitempty" jsonschema:"Number of library items scanned for this type"`
	Files        int     `json:"files" jsonschema:"Number of sized media source files (exceeds items when items hold multiple versions)"`
	SizeGB       float64 `json:"size_gb" jsonschema:"Size in decimal GB (bytes / 10^9)"`
	SizeTB       float64 `json:"size_tb,omitempty" jsonschema:"Size in decimal TB (bytes / 10^12)"`
	SizeTiB      float64 `json:"size_tib,omitempty" jsonschema:"Size in binary TiB (bytes / 2^40)"`
	SizeMB       int64   `json:"size_mb" jsonschema:"Size in decimal MB (bytes / 10^6)"`
	RuntimeHours float64 `json:"runtime_hours,omitempty" jsonschema:"Summed item runtime in hours for this type"`
}

type CodecDistribution struct {
	ItemType          string         `json:"item_type" jsonschema:"Item type scanned (defaults to Movie)"`
	TotalItems        int            `json:"total_items" jsonschema:"Number of library items scanned"`
	TotalMediaSources int            `json:"total_media_sources" jsonschema:"Number of media source files or versions across scanned items"`
	TotalVideoStreams int            `json:"total_video_streams" jsonschema:"Total video streams counted in video_codecs, resolutions, video_ranges, and bit_depths"`
	TotalAudioStreams int            `json:"total_audio_streams" jsonschema:"Total audio tracks counted in audio_codecs across all media sources"`
	VideoCodecs       map[string]int `json:"video_codecs" jsonschema:"Video stream count per codec"`
	AudioCodecs       map[string]int `json:"audio_codecs" jsonschema:"Audio track count per codec (not item count)"`
	Containers        map[string]int `json:"containers" jsonschema:"Media source file count per container"`
	Resolutions       map[string]int `json:"resolutions" jsonschema:"Video stream count per resolution tier"`
	VideoRanges       map[string]int `json:"video_ranges" jsonschema:"Video stream count per HDR or SDR range"`
	BitDepths         map[string]int `json:"bit_depths" jsonschema:"Video stream count per bit depth"`
}

type SizeEntry struct {
	Name       string  `json:"name"`
	ID         string  `json:"id"`
	Type       string  `json:"type"`
	Files      int     `json:"files"`
	SizeGB     float64 `json:"size_gb"`
	SizeMB     int64   `json:"size_mb"`
	Resolution string  `json:"resolution,omitempty"`
	VideoCodec string  `json:"video_codec,omitempty"`
	VideoRange string  `json:"video_range,omitempty"`
	Played     *bool   `json:"played,omitempty"`
	InProgress bool    `json:"in_progress,omitempty"`
}

type PlayedStatusUser struct {
	Name           string `json:"name"`
	IsCaller       bool   `json:"is_caller,omitempty" jsonschema:"True when this user is the connected account"`
	Played         bool   `json:"played"`
	ActualPlayback *bool  `json:"actual_playback,omitempty" jsonschema:"True when a PlaybackStopped activity-log event exists for this user and item"`
	Progress       string `json:"progress,omitempty" jsonschema:"Saved resume percentage and position when playback is in progress"`
	PlayCount      int    `json:"play_count,omitempty"`
	LastPlayed     string `json:"last_played,omitempty"`
	EpisodesPlayed *int   `json:"episodes_played,omitempty"`
	TotalEpisodes  int    `json:"total_episodes,omitempty"`
}

type DuplicateGroup struct {
	Name       string          `json:"name"`
	Year       int             `json:"year"`
	SeriesName string          `json:"series_name,omitempty"`
	Season     *int            `json:"season,omitempty"`
	Episode    *int            `json:"episode,omitempty"`
	MatchRule  string          `json:"match_rule,omitempty"`
	Count      int             `json:"count"`
	Copies     []DuplicateCopy `json:"copies"`
}

type DuplicateCopy struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Year        int     `json:"year,omitempty"`
	SeriesName  string  `json:"series_name,omitempty"`
	Season      *int    `json:"season,omitempty"`
	Episode     *int    `json:"episode,omitempty"`
	LibraryName string  `json:"library_name,omitempty"`
	Path        string  `json:"path,omitempty"`
	SizeBytes   int64   `json:"size_bytes,omitempty"`
	SizeMB      float64 `json:"size_mb,omitempty"`
	SizeGB      float64 `json:"size_gb,omitempty"`
	Resolution  string  `json:"resolution,omitempty"`
	VideoCodec  string  `json:"video_codec,omitempty"`
}

type DuplicateVersion struct {
	Name       string  `json:"name,omitempty"`
	Container  string  `json:"container,omitempty"`
	Path       string  `json:"path,omitempty"`
	SizeBytes  int64   `json:"size_bytes,omitempty"`
	SizeMB     float64 `json:"size_mb,omitempty"`
	SizeGB     float64 `json:"size_gb,omitempty"`
	Resolution string  `json:"resolution,omitempty"`
	VideoCodec string  `json:"video_codec,omitempty"`
}

type MergedVersionItem struct {
	ID           string             `json:"id"`
	Name         string             `json:"name"`
	Year         int                `json:"year,omitempty"`
	SeriesName   string             `json:"series_name,omitempty"`
	Season       *int               `json:"season,omitempty"`
	Episode      *int               `json:"episode,omitempty"`
	LibraryName  string             `json:"library_name,omitempty"`
	VersionCount int                `json:"version_count"`
	Versions     []DuplicateVersion `json:"versions,omitempty"`
}

type PlayedStatusItem struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Type           string `json:"type"`
	Year           int    `json:"year,omitempty"`
	TotalEpisodes  int    `json:"total_episodes,omitempty"`
	RequestedTitle string `json:"requested_title,omitempty" jsonschema:"Original title requested when resolved by partial match"`
	MatchType      string `json:"match_type,omitempty" jsonschema:"Set to sole_partial_match when the exact requested title was absent"`
}

type AnalyticsOutput struct {
	Action             string               `json:"action,omitempty"`
	ActionScope        string               `json:"action_scope,omitempty"`
	User               string               `json:"user,omitempty" jsonschema:"Account whose visible libraries or play state were read"`
	Library            string               `json:"library,omitempty" jsonschema:"Scoped library or folder name when parent_id was passed"`
	ItemType           string               `json:"item_type,omitempty"`
	ItemsScanned       *int                 `json:"items_scanned,omitempty"`
	SizelessSources    *int                 `json:"sizeless_sources,omitempty" jsonschema:"Media sources with no recorded byte size"`
	ExcludedInProgress *int                 `json:"excluded_in_progress,omitempty"`
	Stats              *[]TypeCount         `json:"stats,omitempty"`
	UnreadTypes        []string             `json:"unread_types,omitempty" jsonschema:"Types that failed to read (omitted from counts, not zero)"`
	TotalFiles         *int                 `json:"total_files,omitempty"`
	TotalSizeGB        *float64             `json:"total_size_gb,omitempty" jsonschema:"Total size in decimal GB (bytes / 10^9)"`
	TotalSizeTB        *float64             `json:"total_size_tb,omitempty" jsonschema:"Total size in decimal TB (bytes / 10^12)"`
	TotalSizeTiB       *float64             `json:"total_size_tib,omitempty" jsonschema:"Total size in binary TiB (bytes / 2^40)"`
	TotalSizeMB        *int64               `json:"total_size_mb,omitempty" jsonschema:"Total size in decimal MB (bytes / 10^6)"`
	TotalRuntimeHours  *float64             `json:"total_runtime_hours,omitempty" jsonschema:"Total summed item runtime in hours across counted types"`
	ByType             *[]TypeSize          `json:"by_type,omitempty"`
	SizeReportType     string               `json:"size_report_type,omitempty"`
	SizeReport         *[]SizeEntry         `json:"size_report,omitempty"`
	CodecReport        *CodecDistribution   `json:"codec_report,omitempty"`
	Items              *[]MediaItem         `json:"items,omitempty"`
	TotalCount         *int                 `json:"total_count,omitempty"`
	TotalIsLowerBound  bool                 `json:"total_is_lower_bound,omitempty"`
	Shown              *int                 `json:"shown,omitempty"`
	Days               int                  `json:"days,omitempty"`
	WindowStart        string               `json:"window_start,omitempty" jsonschema:"Local midnight start date (YYYY-MM-DD) for recently_added"`
	UndatedCount       int                  `json:"undated_count,omitempty"`
	TotalGroups        *int                 `json:"total_groups,omitempty"`
	Duplicates         *[]DuplicateGroup    `json:"duplicates,omitempty"`
	MergedVersionCount *int                 `json:"merged_version_count,omitempty"`
	MergedVersions     *[]MergedVersionItem `json:"merged_versions,omitempty"`
	Notes              []string             `json:"notes,omitempty"`
}

// --- Playback Statistics ---

type PlaybackHistoryEntry struct {
	MediaItem
	PlayCount      int    `json:"play_count,omitempty"`
	ActualPlayback *bool  `json:"actual_playback,omitempty"`
	PlayedAt       string `json:"played_at,omitempty" jsonschema:"Timestamp of the latest activity-log playback stop event when verified"`
	Device         string `json:"device,omitempty" jsonschema:"Client or device from the latest activity-log playback stop event when recorded"`
}

type PopularItemEntry struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Type            string   `json:"type"`
	Year            int      `json:"year,omitempty"`
	SeriesName      string   `json:"series_name,omitempty"`
	Genres          []string `json:"genres,omitempty"`
	UsersPlayed     int      `json:"users_played" jsonschema:"Distinct scanned users with lifetime PlayCount > 0"`
	MarkedOnlyUsers int      `json:"marked_only_users,omitempty" jsonschema:"Scanned users who marked the item played with PlayCount 0"`
	TotalPlays      int      `json:"total_plays" jsonschema:"All-time lifetime PlayCount sum across scanned users"`
	LastPlayed      string   `json:"last_played,omitempty"`
}

type PlaybackStatsOutput struct {
	ActionScope string                  `json:"action_scope,omitempty" jsonschema:"Scope, period, type, user set, sort order, and cap summary; state this scope to the user"`
	Notes       []string                `json:"notes,omitempty"`
	TotalCount  *int                    `json:"total_count,omitempty"`
	Shown       *int                    `json:"shown,omitempty"`
	ItemSummary *PlayedStatusItem       `json:"item_summary,omitempty"`
	History     *[]PlaybackHistoryEntry `json:"history,omitempty"`
	Users       *[]PlayedStatusUser     `json:"users,omitempty"`
	MostPlayed  *[]PopularItemEntry     `json:"most_played,omitempty"`
	Unwatched   *[]MediaItem            `json:"unwatched,omitempty"`
}

// --- System Info ---

type WhoamiFolderRef struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
}

type WhoamiPermissions struct {
	EnableRemoteAccess               bool     `json:"enable_remote_access"`
	EnableContentDeletion            bool     `json:"enable_content_deletion"`
	EnableContentDownloading         bool     `json:"enable_content_downloading"`
	EnableMediaPlayback              bool     `json:"enable_media_playback"`
	EnableAudioPlaybackTranscoding   bool     `json:"enable_audio_playback_transcoding"`
	EnableVideoPlaybackTranscoding   bool     `json:"enable_video_playback_transcoding"`
	EnablePlaybackRemuxing           bool     `json:"enable_playback_remuxing"`
	EnableLiveTvAccess               bool     `json:"enable_live_tv_access"`
	EnableLiveTvManagement           bool     `json:"enable_live_tv_management"`
	EnableCollectionManagement       bool     `json:"enable_collection_management"`
	EnableSubtitleManagement         bool     `json:"enable_subtitle_management"`
	EnableLyricManagement            bool     `json:"enable_lyric_management"`
	EnablePublicSharing              bool     `json:"enable_public_sharing"`
	EnableRemoteControlOfOtherUsers  bool     `json:"enable_remote_control_of_other_users"`
	EnableSharedDeviceControl        bool     `json:"enable_shared_device_control"`
	EnableContentDeletionFromFolders []string `json:"enable_content_deletion_from_folders,omitempty"`
	MaxActiveSessions                int      `json:"max_active_sessions,omitempty"`
	RemoteClientBitrateLimit         int      `json:"remote_client_bitrate_limit,omitempty"`
	BlockedTags                      []string `json:"blocked_tags,omitempty"`
}

type WhoamiInfo struct {
	UserID               string             `json:"user_id"`
	Username             string             `json:"username"`
	IsAdmin              *bool              `json:"is_admin,omitempty"`
	IsDisabled           *bool              `json:"is_disabled,omitempty"`
	EnableAllFolders     *bool              `json:"enable_all_folders,omitempty"`
	LibraryTotal         *int               `json:"library_total,omitempty"`
	EnabledFolders       []WhoamiFolderRef  `json:"enabled_folders,omitempty"`
	EnabledFolderIDs     []string           `json:"enabled_folder_ids,omitempty"`
	LibrariesSummary     string             `json:"libraries_summary,omitempty"`
	Permissions          *WhoamiPermissions `json:"permissions,omitempty"`
	MaxParentalRating    *int               `json:"max_parental_rating,omitempty"`
	ParentalUnrestricted bool               `json:"parental_unrestricted,omitempty"`
	MaxParentalSubRating *int               `json:"max_parental_sub_rating,omitempty"`
	LastActivity         string             `json:"last_activity,omitempty"`
	LastLogin            string             `json:"last_login,omitempty"`
	MCPConnectionNote    string             `json:"mcp_connection_note,omitempty"`
}

type StorageFolderEntry struct {
	Path      string   `json:"path"`
	Role      string   `json:"role,omitempty"`
	Roles     []string `json:"roles,omitempty"`
	Library   string   `json:"library,omitempty"`
	Libraries []string `json:"libraries,omitempty"`
}

type StorageMountInfo struct {
	DeviceID       string               `json:"device_id,omitempty"`
	StorageType    string               `json:"storage_type,omitempty"`
	Free           string               `json:"free"`
	FreeBytes      int64                `json:"free_bytes"`
	Used           string               `json:"used,omitempty"`
	UsedBytes      *int64               `json:"used_bytes,omitempty"`
	Total          string               `json:"total,omitempty"`
	TotalBytes     *int64               `json:"total_bytes,omitempty"`
	UsedPercent    *float64             `json:"used_percent,omitempty"`
	LowSpace       bool                 `json:"low_space,omitempty"`
	SharedPoolFree bool                 `json:"shared_pool_free,omitempty"`
	Folders        []StorageFolderEntry `json:"folders"`
}

type ActivityEntryInfo struct {
	Date          string `json:"date"`
	Name          string `json:"name"`
	Type          string `json:"type"`
	Severity      string `json:"severity"`
	Overview      string `json:"overview,omitempty"`
	ShortOverview string `json:"short_overview,omitempty"`
	UserID        string `json:"user_id,omitempty"`
	ItemID        string `json:"item_id,omitempty"`
}

type LogFileSummary struct {
	Name         string `json:"name"`
	DateModified string `json:"date_modified"`
	Size         int64  `json:"size"`
}

type HealthServerSection struct {
	Version                 string `json:"version,omitempty"`
	ServerName              string `json:"server_name,omitempty"`
	HasPendingRestart       *bool  `json:"has_pending_restart,omitempty"`
	MinimumSupportedVersion string `json:"minimum_supported_version,omitempty"`
	Supported               *bool  `json:"supported,omitempty"`
	Note                    string `json:"note,omitempty"`
	Error                   string `json:"error,omitempty"`
}

type HealthStorageMount struct {
	DeviceID string   `json:"device_id,omitempty"`
	Paths    []string `json:"paths"`
	Free     string   `json:"free"`
	Used     string   `json:"used,omitempty"`
	LowSpace bool     `json:"low_space,omitempty"`
}

type HealthStorageSection struct {
	OK     *bool                 `json:"ok,omitempty"`
	Mounts *[]HealthStorageMount `json:"mounts,omitempty"`
	Error  string                `json:"error,omitempty"`
}

type HealthFailedTask struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Status       string `json:"status"`
	EndTime      string `json:"end_time,omitempty"`
	ErrorMessage string `json:"error_message,omitempty"`
}

type HealthTasksSection struct {
	Failed    *[]HealthFailedTask `json:"failed,omitempty"`
	Running   *[]string           `json:"running,omitempty"`
	Cancelled []string            `json:"cancelled,omitempty"`
	Note      string              `json:"note,omitempty"`
	Error     string              `json:"error,omitempty"`
}

type HealthPluginsSection struct {
	NeedsRestart *[]string `json:"needs_restart,omitempty"`
	FailedToLoad *[]string `json:"failed_to_load,omitempty"`
	Disabled     *[]string `json:"disabled,omitempty"`
	Error        string    `json:"error,omitempty"`
}

type HealthLogIssuesSection struct {
	LogFile             string         `json:"log_file,omitempty"`
	Warnings            *int           `json:"warnings,omitempty"`
	Errors              *int           `json:"errors,omitempty"`
	RecentErrors24h     *int           `json:"recent_errors_24h,omitempty"`
	OlderErrors         *int           `json:"older_errors,omitempty"`
	LastErrors          *[]string      `json:"last_errors,omitempty"`
	LastWarnings        *[]string      `json:"last_warnings,omitempty"`
	ErrorsByLogger      map[string]int `json:"errors_by_logger,omitempty"`
	RedactedCredentials int            `json:"redacted_credentials,omitempty"`
	Error               string         `json:"error,omitempty"`
}

type HealthErrorSection struct {
	Error string `json:"error,omitempty"`
}

type HealthBackupsSection struct {
	OK                  *bool  `json:"ok,omitempty"`
	LastBackup          string `json:"last_backup,omitempty"`
	LastBackupAgeDays   *int   `json:"last_backup_age_days,omitempty"`
	BackupServerVersion string `json:"backup_server_version,omitempty"`
	Note                string `json:"note,omitempty"`
	Error               string `json:"error,omitempty"`
}

type SystemInfoOutput struct {
	Action                 string                  `json:"action,omitempty"`
	ActionScope            string                  `json:"action_scope,omitempty"`
	ServerName             string                  `json:"server_name,omitempty"`
	Version                string                  `json:"version,omitempty"`
	ID                     string                  `json:"id,omitempty"`
	StartupWizardCompleted *bool                   `json:"startup_wizard_completed,omitempty"`
	HasPendingRestart      *bool                   `json:"has_pending_restart,omitempty"`
	ScopeNote              string                  `json:"scope_note,omitempty"`
	ServerUTCTime          string                  `json:"server_utc_time,omitempty"`
	IsShuttingDown         bool                    `json:"is_shutting_down,omitempty"`
	CompletedInstallations []string                `json:"completed_installations,omitempty"`
	LocalAddress           string                  `json:"local_address,omitempty"`
	PackageName            string                  `json:"package_name,omitempty"`
	Status                 string                  `json:"status,omitempty"`
	Server                 *HealthServerSection    `json:"server,omitempty"`
	Storage                *HealthStorageSection   `json:"storage,omitempty"`
	Tasks                  *HealthTasksSection     `json:"tasks,omitempty"`
	Plugins                *HealthPluginsSection   `json:"plugins,omitempty"`
	RecentLogIssues        *HealthLogIssuesSection `json:"recent_log_issues,omitempty"`
	Logs                   *HealthErrorSection     `json:"logs,omitempty"`
	Backups                *HealthBackupsSection   `json:"backups,omitempty"`
	Whoami                 *WhoamiInfo             `json:"whoami,omitempty"`
	StorageMounts          *[]StorageMountInfo     `json:"storage_mounts,omitempty"`
	ActivityEntries        *[]ActivityEntryInfo    `json:"activity_entries,omitempty"`
	LogFiles               *[]LogFileSummary       `json:"log_files,omitempty"`
	TotalCount             *int                    `json:"total_count,omitempty"`
	Shown                  *int                    `json:"shown,omitempty"`
	NextStartIndex         *int                    `json:"next_start_index,omitempty"`
	Message                string                  `json:"message,omitempty"`
	Notes                  []string                `json:"notes,omitempty"`
}
