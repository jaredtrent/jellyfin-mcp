package jellyfin

type NoInput struct{}

type LibrariesInput struct {
	UserID string `json:"user_id,omitempty" jsonschema:"Optional username or 32-hex user ID to list only libraries visible to that account (omits server filesystem paths and scan status; omit for the full server library list)"`
}

// --- Discovery & Browsing ---

type SearchInput struct {
	Query            string `json:"query,omitempty" jsonschema:"Name/title substring query (required unless type is Person, Studio, MusicArtist, or Genre; matches names, not plot text)"`
	Type             string `json:"type,omitempty" jsonschema:"Comma-separated item types (Movie, Series, Season, Episode, Audio, MusicAlbum, MusicVideo, Video, BoxSet, Playlist, Book, AudioBook, Photo, PhotoAlbum; omit unless the user specifies types) OR one catalog type: Person (excludes music artists unless person_types includes Artist), Studio, MusicArtist, or Genre (video/item genres, optionally paired like 'Genre,Movie' or 'Genre,Series'; use jellyfin_music action=genres for music genres)"`
	ExcludeItemTypes string `json:"exclude_item_types,omitempty" jsonschema:"Comma-separated item types to omit on item keyword searches (such as Episode)"`
	PersonTypes      string `json:"person_types,omitempty" jsonschema:"Comma-separated roles for type=Person (such as Actor, Director, Writer, Producer, GuestStar, Composer; omit for all roles)"`
	ParentID         string `json:"parent_id,omitempty" jsonschema:"Library name or folder ID to scope search or catalog listing to one library (always pass when a library is named; omit for all libraries)"`
	IsFavorite       *bool  `json:"is_favorite,omitempty" jsonschema:"Filter items, Person, Studio, MusicArtist, or Genre to heart favorites"`
	UserID           string `json:"user_id,omitempty" jsonschema:"Username or user ID for library visibility and favorites (defaults to connected user)"`
	StartIndex       int    `json:"start_index,omitempty" jsonschema:"0-based paging offset (default 0)"`
	Limit            int    `json:"limit,omitempty" jsonschema:"Max results (1 to 500; pass 1 for counts; default 30, or 50 when listing a catalog type without query)"`
}

type BrowseInput struct {
	ParentID          string   `json:"parent_id,omitempty" jsonschema:"Library name/ID"`
	Type              string   `json:"type,omitempty" jsonschema:"Movie, Series, Season, Episode, MusicVideo, Video, Audio, MusicAlbum, BoxSet, Playlist"`
	NameStartsWith    string   `json:"name_starts_with,omitempty" jsonschema:"SortName prefix"`
	Genre             string   `json:"genre,omitempty" jsonschema:"Pipe/comma = OR"`
	Year              *int     `json:"year,omitempty"`
	Studio            string   `json:"studio,omitempty" jsonschema:"Pipe = OR"`
	Person            string   `json:"person,omitempty" jsonschema:"Person name/IDs"`
	PersonTypes       string   `json:"person_types,omitempty" jsonschema:"Actor, Director, Writer, Producer, Composer"`
	Artist            string   `json:"artist,omitempty" jsonschema:"Music artist name/ID (Audio or MusicAlbum)"`
	Tags              string   `json:"tags,omitempty" jsonschema:"Pipe/comma = OR"`
	SeriesStatus      string   `json:"series_status,omitempty" jsonschema:"Continuing or Ended"`
	SortBy            string   `json:"sort_by,omitempty" jsonschema:"SortName, DateCreated, DateLastContentAdded, PremiereDate, CommunityRating, CriticRating, ProductionYear, Runtime, Random, DatePlayed, PlayCount"`
	SortOrder         string   `json:"sort_order,omitempty"`
	IsFavorite        *bool    `json:"is_favorite,omitempty" jsonschema:"Heart favorite"`
	IsLiked           *bool    `json:"is_liked,omitempty" jsonschema:"Thumbs-up (true) or down (false)"`
	IsPlayed          *bool    `json:"is_played,omitempty"`
	IsResumable       *bool    `json:"is_resumable,omitempty"`
	IsMissing         *bool    `json:"is_missing,omitempty" jsonschema:"On-disk (false) or missing (true)"`
	HasTmdbID         *bool    `json:"has_tmdb_id,omitempty"`
	HasImdbID         *bool    `json:"has_imdb_id,omitempty"`
	HasOverview       *bool    `json:"has_overview,omitempty"`
	MinRating         *float64 `json:"min_community_rating,omitempty"`
	MinCriticRating   *float64 `json:"min_critic_rating,omitempty"`
	OfficialRating    string   `json:"official_rating,omitempty" jsonschema:"Pipe/comma = OR"`
	MaxOfficialRating string   `json:"max_official_rating,omitempty" jsonschema:"Ceiling rating"`
	HasSubtitles      *bool    `json:"has_subtitles,omitempty"`
	AudioLanguages    string   `json:"audio_languages,omitempty" jsonschema:"ISO codes (12+)"`
	SubtitleLanguages string   `json:"subtitle_languages,omitempty" jsonschema:"Include-only ISO codes"`
	Resolution        string   `json:"resolution,omitempty"`
	MinResolution     string   `json:"min_resolution,omitempty"`
	MinHeight         *int     `json:"min_height,omitempty"`
	MaxHeight         *int     `json:"max_height,omitempty"`
	MinWidth          *int     `json:"min_width,omitempty"`
	MaxWidth          *int     `json:"max_width,omitempty"`
	IsHD              *bool    `json:"is_hd,omitempty"`
	Is4K              *bool    `json:"is_4k,omitempty"`
	GroupBySeries     *bool    `json:"group_by_series,omitempty" jsonschema:"With type=Episode, group by series"`
	MinDateCreated    string   `json:"min_date_created,omitempty" jsonschema:"Added >= YYYY-MM-DD"`
	MaxDateCreated    string   `json:"max_date_created,omitempty" jsonschema:"Added <= YYYY-MM-DD"`
	MinPremiereDate   string   `json:"min_premiere_date,omitempty" jsonschema:"Premiere >= YYYY-MM-DD"`
	MaxPremiereDate   string   `json:"max_premiere_date,omitempty" jsonschema:"Premiere <= YYYY-MM-DD"`
	Limit             int      `json:"limit,omitempty" jsonschema:"Default 50, max 500 (1 for counts)"`
	StartIndex        int      `json:"start_index,omitempty"`
	UserID            string   `json:"user_id,omitempty" jsonschema:"Username/ID (defaults to connected user)"`
}

type GetItemInput struct {
	ItemID      string `json:"item_id" jsonschema:"Single 32-hex Jellyfin item ID or exact item title (such as 'Night Ferry' or 'Night Ferry (2023)'; one item per call)"`
	UserID      string `json:"user_id,omitempty" jsonschema:"Username or user ID whose watch state and resume point appear in user_data (defaults to connected user)"`
	PeopleLimit *int   `json:"people_limit,omitempty" jsonschema:"Max non-Director/Writer cast and crew entries in people (1-500, default 15; every Director and Writer is always kept)"`
}

type RecommendationsInput struct {
	Action           string `json:"action" jsonschema:"next_up ('watch next' TV), resume (Continue Watching), upcoming (unaired TV), movie_recs, latest ('what is new'), suggestions ('recommend something', NOT 'watch next'), similar (needs item_id), or recently_played"`
	ItemID           string `json:"item_id,omitempty" jsonschema:"32-hex seed ID for similar"`
	SeriesID         string `json:"series_id,omitempty" jsonschema:"Series title or ID for next_up"`
	ParentID         string `json:"parent_id,omitempty" jsonschema:"Library name or ID for latest, next_up, resume, upcoming, movie_recs, recently_played"`
	Type             string `json:"type,omitempty" jsonschema:"Item type for latest, resume, or suggestions (Movie, Episode, Series, Audio)"`
	MediaType        string `json:"media_type,omitempty" jsonschema:"Media type for suggestions (Video, Audio, Photo, Book)"`
	IsPlayed         *bool  `json:"is_played,omitempty" jsonschema:"Played filter for latest"`
	GroupItems       *bool  `json:"group_items,omitempty" jsonschema:"Group episodes by series on latest (default true; false with type='Episode' for single episodes)"`
	EnableRewatching *bool  `json:"enable_rewatching,omitempty" jsonschema:"Include finished series on next_up"`
	Rewatching       *bool  `json:"rewatching,omitempty" jsonschema:"Alias for enable_rewatching"`
	NextUpDateCutoff string `json:"next_up_date_cutoff,omitempty" jsonschema:"Cutoff YYYY-MM-DD for next_up"`
	CutoffDate       string `json:"cutoff_date,omitempty" jsonschema:"Alias for next_up_date_cutoff"`
	EnableResumable  *bool  `json:"enable_resumable,omitempty" jsonschema:"Include resumable episodes on next_up (default true)"`
	CategoryLimit    *int   `json:"category_limit,omitempty" jsonschema:"Max groups on movie_recs (1-50, default 5)"`
	StartIndex       *int   `json:"start_index,omitempty" jsonschema:"0-based offset for next_up or recently_played"`
	Limit            int    `json:"limit,omitempty" jsonschema:"Max items (1-500): movie_recs per group (default 8), suggestions (default 10), others (default 25)"`
	UserID           string `json:"user_id,omitempty" jsonschema:"Username or user ID"`
}

// --- Media Navigation ---

type TVShowsInput struct {
	Action           string `json:"action" jsonschema:"seasons (library seasons with episode_count and played/unplayed_count; pass user_id for another user), episodes (library episodes across all seasons or one season_number/season_id, with paging, position, last_played, and user_id), or next_up (TV episodes only in recent-activity order, 1 per series; pass parent_id when a library is named; includes resumable episodes; see jellyfin_recommendations next_up, resume for movies, and upcoming for unaired episodes)"`
	SeriesID         string `json:"series_id,omitempty" jsonschema:"Series title or 32-hex ID (pass title directly without searching first; required for seasons and episodes, optional filter for next_up)"`
	SeasonNumber     *int   `json:"season_number,omitempty" jsonschema:"Optional season number for episodes (0 for Specials, 1 for Season 1; omit with season_id unset for all seasons in order)"`
	SeasonID         string `json:"season_id,omitempty" jsonschema:"Optional 32-hex season ID from seasons for episodes (requires series_id; call seasons to map names)"`
	ParentID         string `json:"parent_id,omitempty" jsonschema:"Library name (pass directly when a library such as 'TV Shows' is named) or folder ID for next_up"`
	EnableRewatching *bool  `json:"enable_rewatching,omitempty" jsonschema:"Include completed series for rewatching on next_up"`
	Rewatching       *bool  `json:"rewatching,omitempty" jsonschema:"Alias for enable_rewatching"`
	NextUpDateCutoff string `json:"next_up_date_cutoff,omitempty" jsonschema:"Cutoff date YYYY-MM-DD for next_up (omit series not watched since this date)"`
	EnableResumable  *bool  `json:"enable_resumable,omitempty" jsonschema:"Include partially watched resumable episodes on next_up (default true)"`
	StartIndex       *int   `json:"start_index,omitempty" jsonschema:"0-based paging offset for episodes or next_up"`
	Limit            int    `json:"limit,omitempty" jsonschema:"Max results (default 25, max 500 on next_up; optional page size 1-500 on episodes)"`
	UserID           string `json:"user_id,omitempty" jsonschema:"Username or user ID for watch progress, resume position, and next_up (defaults to connected user)"`
}

type MusicInput struct {
	Action     string `json:"action" jsonschema:"artists (performers on any track, including guests), album_artists (primary album artists), genres (music genres across music libraries or one parent_id), or instant_mix (temporary track mix from one seed item_id)"`
	Query      string `json:"query,omitempty" jsonschema:"Case-insensitive name substring filter (artist names on artists/album_artists; genre names on genres; pass genre to filter artists by genre)"`
	ItemID     string `json:"item_id,omitempty" jsonschema:"Single 32-hex seed ID for instant_mix only (Audio, MusicAlbum, MusicArtist from artists, Playlist, or MusicGenre from genres; names and non-music types rejected)"`
	ParentID   string `json:"parent_id,omitempty" jsonschema:"Music library name or folder ID for artists, album_artists, or genres (omit for all music libraries)"`
	Genre      string `json:"genre,omitempty" jsonschema:"Genre filter (pipe/comma = OR) for artists or album_artists"`
	IsFavorite *bool  `json:"is_favorite,omitempty" jsonschema:"Filter artists, album_artists, or genres to heart favorites"`
	SortBy     string `json:"sort_by,omitempty" jsonschema:"Sort for artists, album_artists, or genres: SortName (default), SongCount, AlbumCount, DateCreated, PremiereDate, PlayCount, or DatePlayed"`
	SortOrder  string `json:"sort_order,omitempty" jsonschema:"Ascending or Descending for artists, album_artists, or genres"`
	StartIndex *int   `json:"start_index,omitempty" jsonschema:"0-based paging offset for artists, album_artists, or genres (default 0)"`
	Limit      int    `json:"limit,omitempty" jsonschema:"Max results (1-500; default 50 for artists, album_artists, and genres; default 25 for instant_mix)"`
	UserID     string `json:"user_id,omitempty" jsonschema:"Username or user ID for library visibility, favorites, and instant_mix (defaults to connected user)"`
}

// --- User Media Management ---

type UserDataInput struct {
	Action         string   `json:"action" jsonschema:"User-data action"`
	ItemID         string   `json:"item_id,omitempty" jsonschema:"32-hex item GUID or exact item title (pass item_id or item_ids)"`
	ItemIDs        []string `json:"item_ids,omitempty" jsonschema:"Multiple item GUIDs or exact titles for batch writes (at most 50)"`
	UserID         string   `json:"user_id,omitempty" jsonschema:"Username or 32-hex user ID (all actions; omit for connected user)"`
	Rating         *float64 `json:"rating,omitempty" jsonschema:"Rating 0-10 for rate or set_user_data"`
	PlayCount      *int     `json:"play_count,omitempty" jsonschema:"Non-negative play count for set_user_data"`
	PositionTicks  *int64   `json:"position_ticks,omitempty" jsonschema:"Non-negative position in ticks for set_user_data (10,000,000 = 1s)"`
	Played         *bool    `json:"played,omitempty" jsonschema:"Played flag for set_user_data"`
	DatePlayed     string   `json:"date_played,omitempty" jsonschema:"Optional play timestamp (YYYY-MM-DD or RFC 3339, server TZ) for mark_played"`
	LastPlayedDate string   `json:"last_played_date,omitempty" jsonschema:"Optional last-played timestamp (YYYY-MM-DD or RFC 3339, server TZ) for set_user_data"`
	Confirm        *bool    `json:"confirm,omitempty" jsonschema:"Leave unset so the user is asked to confirm mark_unplayed or set_user_data; never set true before CONFIRMATION REQUIRED"`
}

type PlaylistsInput struct {
	Action     string   `json:"action" jsonschema:"Playlist action"`
	PlaylistID string   `json:"playlist_id,omitempty" jsonschema:"Playlist name or ID (all actions except list and create)"`
	UserID     string   `json:"user_id,omitempty" jsonschema:"Username/ID: list/get scope, create owner, or share/unshare target (omit elsewhere)"`
	Name       string   `json:"name,omitempty" jsonschema:"Playlist name for create or update"`
	IsPublic   *bool    `json:"is_public,omitempty" jsonschema:"Public flag for create or update (false removes access)"`
	CanEdit    *bool    `json:"can_edit,omitempty" jsonschema:"Grant edit access on share (default false)"`
	ItemIDs    []string `json:"item_ids,omitempty" jsonschema:"Hex item IDs: optional on create (omit for empty), required on add_items/remove_items"`
	EntryIDs   []string `json:"entry_ids,omitempty" jsonschema:"Exact entry_id values from get for remove_items"`
	ItemID     string   `json:"item_id,omitempty" jsonschema:"Item ID for move_item (first match unless entry_id set)"`
	EntryID    string   `json:"entry_id,omitempty" jsonschema:"Exact entry_id from get for move_item"`
	Position   *int     `json:"position,omitempty" jsonschema:"0-based insert index for add_items (omit to append)"`
	NewIndex   *int     `json:"new_index,omitempty" jsonschema:"0-based target index for move_item"`
	MediaType  string   `json:"media_type,omitempty" jsonschema:"Optional Audio, Video, Photo, Book, or Unknown for create"`
	StartIndex *int     `json:"start_index,omitempty" jsonschema:"0-based offset for list or get"`
	Limit      int      `json:"limit,omitempty" jsonschema:"Max entries for list or get"`
	SortBy     string   `json:"sort_by,omitempty" jsonschema:"List sort: SortName, DateCreated, PremiereDate, Runtime, or DatePlayed"`
	SortOrder  string   `json:"sort_order,omitempty" jsonschema:"Ascending or Descending for list"`
	DryRun     *bool    `json:"dry_run,omitempty" jsonschema:"Preview remove_items, move_item, or deduplicate (default true on deduplicate)"`
	Confirm    *bool    `json:"confirm,omitempty" jsonschema:"Leave unset so the user is asked to confirm delete, remove_items, unshare, update (is_public=false), move_item, or deduplicate (dry_run=false); call with confirm unset first, never ask in plain text first"`
}

type CollectionsInput struct {
	Action       string   `json:"action" jsonschema:"BoxSet action: create (ask user agreement first), add_items (ask user agreement first), remove_items, delete, or item_collections (read-only)"`
	CollectionID string   `json:"collection_id,omitempty" jsonschema:"BoxSet name or ID (required with item_ids for add_items or remove_items; required for delete; omit on create and item_collections)"`
	Name         string   `json:"name,omitempty" jsonschema:"Collection name for create"`
	ItemID       string   `json:"item_id,omitempty" jsonschema:"32-hex item ID (required for item_collections; omit on other actions)"`
	ItemIDs      []string `json:"item_ids,omitempty" jsonschema:"Hex item IDs (required with collection_id for add_items or remove_items; optional initial members on create)"`
	ParentID     string   `json:"parent_id,omitempty" jsonschema:"Optional parent library name or folder ID for create"`
	IsLocked     *bool    `json:"is_locked,omitempty" jsonschema:"Freeze collection metadata on create so scrapers do not overwrite it (default false)"`
	Confirm      *bool    `json:"confirm,omitempty" jsonschema:"Leave unset so the user is asked to confirm remove_items or delete; call with confirm unset first, never set true before CONFIRMATION REQUIRED"`
}

// --- Playback & Sessions ---

type SessionsInput struct {
	Action                string `json:"action" jsonschema:"list (live sessions watching or connected right now) or resume (use for 'in the middle of', 'haven't finished', or Continue Watching: saved in-progress items and exact stop positions; pass user_id='all' for household; excludes unstarted Next Up)"`
	Limit                 int    `json:"limit,omitempty" jsonschema:"For resume only: max items (1 to 500, default 25; omit on list)"`
	UserID                string `json:"user_id,omitempty" jsonschema:"Username or user ID (on list, omit for all sessions or filter to one user; on resume, omit for connected user, pass username/ID for one user, or pass 'all' as admin for everyone in the household)"`
	ActiveWithinSeconds   *int   `json:"active_within_seconds,omitempty" jsonschema:"For list: only sessions active within the last N seconds (such as 3600 for 1h; omit for all held sessions)"`
	DeviceID              string `json:"device_id,omitempty" jsonschema:"For list: filter sessions by Jellyfin DeviceId or device/client name substring (not username)"`
	IncludeItemTypes      string `json:"include_item_types,omitempty" jsonschema:"For resume: comma-separated playable types, such as Movie or Episode (defaults to playable items)"`
	ParentID              string `json:"parent_id,omitempty" jsonschema:"For resume: library name or folder ID (such as 'Movies')"`
	SearchTerm            string `json:"search_term,omitempty" jsonschema:"For resume: title substring to check exact stop position (if 0 matches, check jellyfin_playback_stats played_status when monitor-media is enabled)"`
	ExcludeActiveSessions *bool  `json:"exclude_active_sessions,omitempty" jsonschema:"For resume: set true to omit items playing right now in an active session"`
}

type PlaybackInput struct {
	Action              string   `json:"action" jsonschema:"PascalCase command (PlayNow, PlayShuffle, PlayInstantMix, Stop, and GoHome interrupt; PlayNext/PlayLast queue; ChannelUp/ChannelDown step Live TV)"`
	SessionID           string   `json:"session_id" jsonschema:"Session ID or device name from jellyfin_sessions list"`
	ItemIDs             []string `json:"item_ids,omitempty" jsonschema:"Item, container, or LiveTvChannel IDs for Play*"`
	ItemID              string   `json:"item_id,omitempty" jsonschema:"Single ID for DisplayContent or Play*"`
	StartIndex          *int     `json:"start_index,omitempty" jsonschema:"0-based index in item_ids"`
	StartPositionTicks  *int64   `json:"start_position_ticks,omitempty" jsonschema:"Start ticks for Play* (or pass position)"`
	MediaSourceID       string   `json:"media_source_id,omitempty" jsonschema:"MediaSourceId for Play*"`
	AudioStreamIndex    *int     `json:"audio_stream_index,omitempty" jsonschema:"Audio stream index (Play* or SetAudioStreamIndex)"`
	SubtitleStreamIndex *int     `json:"subtitle_stream_index,omitempty" jsonschema:"Subtitle stream index (-1 turns off)"`
	Position            string   `json:"position,omitempty" jsonschema:"'h:mm:ss', 'm:ss', or seconds (Seek or Play*)"`
	OffsetSeconds       *int64   `json:"offset_seconds,omitempty" jsonschema:"Relative seconds (+/-) for Seek"`
	SeekTicks           *int64   `json:"seek_position_ticks,omitempty" jsonschema:"Position in 100-ns ticks for Seek"`
	Volume              *int     `json:"volume,omitempty" jsonschema:"App volume 0-100 for SetVolume"`
	MaxStreamingBitrate *int64   `json:"max_streaming_bitrate,omitempty" jsonschema:"Bitrate in bps for SetMaxStreamingBitrate"`
	Message             string   `json:"message,omitempty" jsonschema:"Text for SendMessage"`
	Header              string   `json:"header,omitempty" jsonschema:"Header title for SendMessage"`
	TimeoutMs           *int64   `json:"timeout_ms,omitempty" jsonschema:"Auto-hide timeout (ms) for SendMessage"`
}

// --- Administration ---

type SystemInfoInput struct {
	Action     string `json:"action" jsonschema:"Diagnostic action"`
	Limit      int    `json:"limit,omitempty" jsonschema:"Max entries (1-500): activity_log (default 50), logs (default 25), log_file (default 100)"`
	StartIndex *int   `json:"start_index,omitempty" jsonschema:"0-based offset for activity_log paging"`
	Name       string `json:"name,omitempty" jsonschema:"Log file name for log_file (list with logs)"`
	UserID     string `json:"user_id,omitempty" jsonschema:"Username or user ID for activity_log"`
	HasUserID  *bool  `json:"has_user_id,omitempty" jsonschema:"activity_log: false for system events, true for user events"`
	ItemID     string `json:"item_id,omitempty" jsonschema:"32-hex item ID for activity_log"`
	LogType    string `json:"log_type,omitempty" jsonschema:"Filter for logs: main (default), ffmpeg, or all"`
	Severity   string `json:"severity,omitempty" jsonschema:"log_file: all, warn, error, warn+error. activity_log: warn+error, error, or Information,Warning,Error,Critical"`
	MinDate    string `json:"min_date,omitempty" jsonschema:"Start YYYY-MM-DD or RFC 3339"`
	MaxDate    string `json:"max_date,omitempty" jsonschema:"End YYYY-MM-DD or RFC 3339"`
	Days       *int   `json:"days,omitempty" jsonschema:"Lookback days from local midnight for activity_log (7 = past week)"`
	Contains   string `json:"contains,omitempty" jsonschema:"Case-insensitive text search for log_file or activity_log"`
	Type       string `json:"type,omitempty" jsonschema:"Event code for activity_log (PlaybackStopped, AuthenticationFailed; NOT text search, use contains)"`
	SortBy     string `json:"sort_by,omitempty" jsonschema:"Sort field for activity_log (default date)"`
	SortOrder  string `json:"sort_order,omitempty" jsonschema:"Sort direction for activity_log"`
}

type UsersInput struct {
	Action           string         `json:"action"`
	UserID           string         `json:"user_id,omitempty" jsonschema:"Username or user ID"`
	Username         string         `json:"username,omitempty" jsonschema:"Username for create"`
	NewName          string         `json:"new_name,omitempty" jsonschema:"New username for rename"`
	Password         string         `json:"password,omitempty" jsonschema:"Password for create or update_password"`
	CurrentPassword  string         `json:"current_password,omitempty" jsonschema:"Current password when changing own password"`
	ResetPassword    *bool          `json:"reset_password,omitempty" jsonschema:"Set true on update_password to clear password"`
	IsAdmin          *bool          `json:"is_admin,omitempty" jsonschema:"Admin flag for update_policy"`
	IsDisabled       *bool          `json:"is_disabled,omitempty" jsonschema:"Disable flag for update_policy"`
	EnableAllFolders *bool          `json:"enable_all_folders,omitempty" jsonschema:"Access all libraries"`
	EnabledFolderIDs []string       `json:"enabled_folder_ids,omitempty" jsonschema:"Library names or IDs replacing allowed libraries"`
	Policy           map[string]any `json:"policy,omitempty" jsonschema:"PascalCase UserPolicy object merged on update_policy (EnableContentDownloading, EnableRemoteAccess, MaxParentalRating, BlockUnratedItems, BlockedTags, AllowedTags, AccessSchedules, MaxActiveSessions, RemoteClientBitrateLimit, EnableAllDevices, EnabledDevices, EnableLiveTvAccess, EnableLiveTvManagement)"`
	Confirm          *bool          `json:"confirm,omitempty" jsonschema:"Leave unset so the user is asked to confirm delete, rename, update_policy, update_password, qc_authorize, or update_config (with config); never set true before CONFIRMATION REQUIRED"`
	Config           map[string]any `json:"config,omitempty" jsonschema:"PascalCase UserConfiguration object for update_config (use policy on update_policy for permissions)"`
	Code             string         `json:"code,omitempty" jsonschema:"6-digit device code for qc_authorize"`
	SubtitleLanguage string         `json:"subtitle_language,omitempty" jsonschema:"Subtitle ISO 639-2 code or language name"`
	AudioLanguage    string         `json:"audio_language,omitempty" jsonschema:"Audio ISO 639-2 code or language name"`
	PlayDefaultAudio *bool          `json:"play_default_audio,omitempty" jsonschema:"Play default audio track"`
}

type LibraryManageInput struct {
	Action              string         `json:"action" jsonschema:"Library, scan, item, or folder action"`
	ItemID              string         `json:"item_id,omitempty" jsonschema:"Library/item name or ID"`
	ItemIDs             []string       `json:"item_ids,omitempty" jsonschema:"Batch IDs/titles for delete_item"`
	FolderName          string         `json:"folder_name,omitempty" jsonschema:"Library name or ID (required on folder/path/options; optional filter on list_folders)"`
	NewName             string         `json:"new_name,omitempty" jsonschema:"New name for rename_folder"`
	CollectionType      string         `json:"collection_type,omitempty" jsonschema:"add_folder (default mixed) or available_options"`
	Path                string         `json:"path,omitempty" jsonschema:"Server path"`
	Paths               []string       `json:"paths,omitempty" jsonschema:"Initial paths for add_folder"`
	LibraryOptions      map[string]any `json:"library_options,omitempty" jsonschema:"PascalCase LibraryOptions (EnableRealtimeMonitor; TypeOptions merges by Type)"`
	MetadataRefreshMode string         `json:"metadata_refresh_mode,omitempty" jsonschema:"Default FullRefresh; None skips metadata"`
	ImageRefreshMode    string         `json:"image_refresh_mode,omitempty" jsonschema:"Default FullRefresh; None skips images"`
	RegenerateTrickplay *bool          `json:"regenerate_trickplay,omitempty" jsonschema:"Rebuild trickplay"`
	ReplaceMetadata     *bool          `json:"replace_all_metadata,omitempty" jsonschema:"Overwrite metadata (false fills missing)"`
	ReplaceImages       *bool          `json:"replace_all_images,omitempty" jsonschema:"Overwrite images (false fills missing)"`
	RefreshLibrary      *bool          `json:"refresh_library,omitempty" jsonschema:"Start scan after folder/path change"`
	IncludeFiles        *bool          `json:"include_files,omitempty" jsonschema:"Default true"`
	IncludeDirectories  *bool          `json:"include_directories,omitempty" jsonschema:"Default true"`
	Confirm             *bool          `json:"confirm,omitempty" jsonschema:"Leave unset so the user is asked to confirm delete_item, remove_*, rename_folder, update_options, or replace_all_*; never set true before CONFIRMATION REQUIRED"`
}

type PluginsInput struct {
	Action       string           `json:"action" jsonschema:"Plugin or repository action"`
	PluginID     string           `json:"plugin_id,omitempty" jsonschema:"Plugin GUID or name from list (enable, disable, uninstall, get_config, update_config, cancel_install; optional filter on list_packages)"`
	Version      string           `json:"version,omitempty" jsonschema:"Plugin version (optional on enable, disable, or uninstall when one version is installed; optional on install to pick a version or roll back)"`
	PackageName  string           `json:"package_name,omitempty" jsonschema:"Package name (required on install; package name or ID on cancel_install; optional name filter on list_packages)"`
	AssemblyGUID string           `json:"assembly_guid,omitempty" jsonschema:"Optional catalog GUID to disambiguate same-named packages on install or target cancel_install"`
	RepoURL      string           `json:"repository_url,omitempty" jsonschema:"Repository manifest URL (optional source on install; optional URL or repository name filter on list_packages)"`
	Confirm      *bool            `json:"confirm,omitempty" jsonschema:"Leave unset so the user is asked to confirm disable, uninstall, install, cancel_install, update_config, or set_repos; never set true before CONFIRMATION REQUIRED"`
	Config       map[string]any   `json:"config,omitempty" jsonschema:"Fields merged into plugin config on update_config (omit redacted fields)"`
	Repos        []map[string]any `json:"repos,omitempty" jsonschema:"Full [{Name, Url, Enabled}] array replacing repositories on set_repos (unique http/https Url per entry; Enabled defaults to true)"`
}

// PluginRepoEntry is a validated, normalized plugin repository entry for POST /Repositories.
type PluginRepoEntry struct {
	Name    string `json:"Name"`
	URL     string `json:"Url"`
	Enabled bool   `json:"Enabled"`
}

// ToMap converts the entry into the PascalCase map expected by Jellyfin's /Repositories endpoint.
func (r PluginRepoEntry) ToMap() map[string]any {
	return map[string]any{
		"Name":    r.Name,
		"Url":     r.URL,
		"Enabled": r.Enabled,
	}
}

type LiveTVInput struct {
	Action                string         `json:"action"`
	ChannelID             string         `json:"channel_id,omitempty" jsonschema:"Channel ID, number ('7.1'), or name"`
	ChannelIDs            []string       `json:"channel_ids,omitempty" jsonschema:"Channel IDs, numbers, or names (programs)"`
	ProgramID             string         `json:"program_id,omitempty"`
	RecordingID           string         `json:"recording_id,omitempty"`
	TimerID               string         `json:"timer_id,omitempty" jsonschema:"Timer or series rule ID"`
	SeriesTimerID         string         `json:"series_timer_id,omitempty"`
	UserID                string         `json:"user_id,omitempty"`
	Query                 string         `json:"query,omitempty" jsonschema:"Title substring filter"`
	Type                  string         `json:"type,omitempty" jsonschema:"TV or Radio"`
	IsFavorite            *bool          `json:"is_favorite,omitempty" jsonschema:"Filter channels only (mark with my-media)"`
	IsAiring              *bool          `json:"is_airing,omitempty"`
	HasAired              *bool          `json:"has_aired,omitempty"`
	MinStartDate          string         `json:"min_start_date,omitempty" jsonschema:"RFC 3339 or 'YYYY-MM-DD HH:MM'"`
	MaxStartDate          string         `json:"max_start_date,omitempty" jsonschema:"With min_end_date=A, overlaps [A,B]"`
	MinEndDate            string         `json:"min_end_date,omitempty"`
	MaxEndDate            string         `json:"max_end_date,omitempty"`
	IsMovie               *bool          `json:"is_movie,omitempty"`
	IsSeries              *bool          `json:"is_series,omitempty"`
	IsNews                *bool          `json:"is_news,omitempty"`
	IsSports              *bool          `json:"is_sports,omitempty"`
	IsInProgress          *bool          `json:"is_in_progress,omitempty"`
	StartIndex            *int           `json:"start_index,omitempty"`
	Limit                 int            `json:"limit,omitempty"`
	SortBy                string         `json:"sort_by,omitempty"`
	SortOrder             string         `json:"sort_order,omitempty"`
	Name                  string         `json:"name,omitempty"`
	StartDate             string         `json:"start_date,omitempty" jsonschema:"Manual timer start ('YYYY-MM-DD HH:MM')"`
	EndDate               string         `json:"end_date,omitempty" jsonschema:"Manual timer end"`
	PostPaddingSeconds    *int           `json:"post_padding_seconds,omitempty"`
	Priority              *int           `json:"priority,omitempty"`
	KeepUpTo              *int           `json:"keep_up_to,omitempty"`
	RecordNewOnly         *bool          `json:"record_new_only,omitempty"`
	SkipEpisodesInLibrary *bool          `json:"skip_episodes_in_library,omitempty"`
	Options               map[string]any `json:"options,omitempty" jsonschema:"Map: pre_padding_seconds, is_pre_padding_required, is_post_padding_required, keep_until, record_any_time, record_any_channel, days, day_pattern, genres, is_kids, status, is_active, is_scheduled"`
	Confirm               *bool          `json:"confirm,omitempty" jsonschema:"Leave unset so the user is asked to confirm delete_recording, cancel_*, or update_*; set on follow-up turn after CONFIRMATION REQUIRED"`
}

// LiveTVTimerOptions holds validated fields decoded from LiveTVInput.Options.
type LiveTVTimerOptions struct {
	IsKids                *bool    `json:"is_kids,omitempty"`
	Genres                []string `json:"genres,omitempty"`
	Status                string   `json:"status,omitempty"`
	IsActive              *bool    `json:"is_active,omitempty"`
	IsScheduled           *bool    `json:"is_scheduled,omitempty"`
	PrePaddingSeconds     *int     `json:"pre_padding_seconds,omitempty"`
	IsPrePaddingRequired  *bool    `json:"is_pre_padding_required,omitempty"`
	IsPostPaddingRequired *bool    `json:"is_post_padding_required,omitempty"`
	KeepUntil             string   `json:"keep_until,omitempty"`
	RecordAnyTime         *bool    `json:"record_any_time,omitempty"`
	RecordAnyChannel      *bool    `json:"record_any_channel,omitempty"`
	Days                  []string `json:"days,omitempty"`
	DayPattern            string   `json:"day_pattern,omitempty"`
	PostPaddingSeconds    *int     `json:"post_padding_seconds,omitempty"`
	Priority              *int     `json:"priority,omitempty"`
	KeepUpTo              *int     `json:"keep_up_to,omitempty"`
	RecordNewOnly         *bool    `json:"record_new_only,omitempty"`
	SkipEpisodesInLibrary *bool    `json:"skip_episodes_in_library,omitempty"`
}

// --- Metadata & Content ---

type MetadataInput struct {
	Action                   string            `json:"action"`
	ItemID                   string            `json:"item_id,omitempty"`
	ItemIDs                  []string          `json:"item_ids,omitempty" jsonschema:"batch_update (<=50) or merge_versions (2+)"`
	SearchType               string            `json:"search_type,omitempty" jsonschema:"Book|BoxSet|Movie|MusicAlbum|MusicArtist|MusicVideo|Person|Series|Trailer"`
	SearchQuery              string            `json:"search_query,omitempty"`
	SearchYear               *int              `json:"search_year,omitempty"`
	SearchLanguage           string            `json:"search_language,omitempty"`
	IncludeDisabledProviders *bool             `json:"include_disabled_providers,omitempty"`
	ProviderName             string            `json:"provider_name,omitempty"`
	ProviderID               string            `json:"provider_id,omitempty"`
	ProviderIDs              map[string]string `json:"provider_ids,omitempty" jsonschema:"search/apply; update merges (empty removes, {} clears)"`
	ReplaceAllImages         *bool             `json:"replace_all_images,omitempty" jsonschema:"apply default true; false keeps posters"`
	ContentType              string            `json:"content_type,omitempty" jsonschema:"Folder override from editor_info"`
	Name                     string            `json:"name,omitempty"`
	Overview                 string            `json:"overview,omitempty"`
	Genres                   []string          `json:"genres,omitempty" jsonschema:"Replaces full list ([] clears)"`
	Tags                     []string          `json:"tags,omitempty" jsonschema:"Replaces full list ([] clears)"`
	Studios                  []string          `json:"studios,omitempty" jsonschema:"Replaces full list ([] clears)"`
	Year                     *int              `json:"production_year,omitempty"`
	CommunityRating          *float64          `json:"community_rating,omitempty" jsonschema:"0-10"`
	OfficialRating           string            `json:"official_rating,omitempty"`
	SortName                 string            `json:"sort_name,omitempty"`
	DisplayOrder             string            `json:"display_order,omitempty" jsonschema:"Series: aired|dvd|absolute; BoxSet: PremiereDate|SortName"`
	LockData                 *bool             `json:"lock_data,omitempty"`
	LockedFields             []string          `json:"locked_fields,omitempty" jsonschema:"Cast|Genres|ProductionLocations|Studios|Tags|Name|Overview|Runtime|OfficialRating ([] clears)"`
	Fields                   map[string]any    `json:"fields,omitempty" jsonschema:"Map: add_tags, remove_tags, add_genres, remove_genres, add_studios, remove_studios (per-item deltas), original_title, tagline, premiere_date, end_date, critic_rating, custom_rating, people, artists, album_artists, index_number, parent_index_number, airs_before_season_number, airs_after_season_number, airs_before_episode_number, video_3d_format, preferred_metadata_language, preferred_metadata_country_code"`
	DryRun                   *bool             `json:"dry_run,omitempty" jsonschema:"Preview only (default false update, true batch_update; pass false without confirm to prompt)"`
	Confirm                  *bool             `json:"confirm,omitempty" jsonschema:"Leave unset so the user is asked to confirm; never set true before CONFIRMATION REQUIRED"`
}

// MetadataPersonCredit represents a validated cast or crew credit entry in MetadataExtraFields.People.
type MetadataPersonCredit struct {
	Name string `json:"Name"`
	Type string `json:"Type,omitempty"`
	Role string `json:"Role,omitempty"`
}

// MetadataExtraFields holds validated fields decoded from MetadataInput.Fields.
type MetadataExtraFields struct {
	AddGenres                    []string               `json:"add_genres,omitempty"`
	RemoveGenres                 []string               `json:"remove_genres,omitempty"`
	AddTags                      []string               `json:"add_tags,omitempty"`
	RemoveTags                   []string               `json:"remove_tags,omitempty"`
	AddStudios                   []string               `json:"add_studios,omitempty"`
	RemoveStudios                []string               `json:"remove_studios,omitempty"`
	OriginalTitle                string                 `json:"original_title,omitempty"`
	Tagline                      string                 `json:"tagline,omitempty"`
	People                       []MetadataPersonCredit `json:"people,omitempty"`
	Artists                      []string               `json:"artists,omitempty"`
	AlbumArtists                 []string               `json:"album_artists,omitempty"`
	PremiereDate                 string                 `json:"premiere_date,omitempty"`
	EndDate                      string                 `json:"end_date,omitempty"`
	CriticRating                 *float64               `json:"critic_rating,omitempty"`
	CustomRating                 string                 `json:"custom_rating,omitempty"`
	IndexNumber                  *int                   `json:"index_number,omitempty"`
	ParentIndexNumber            *int                   `json:"parent_index_number,omitempty"`
	AirsBeforeSeasonNumber       *int                   `json:"airs_before_season_number,omitempty"`
	AirsAfterSeasonNumber        *int                   `json:"airs_after_season_number,omitempty"`
	AirsBeforeEpisodeNumber      *int                   `json:"airs_before_episode_number,omitempty"`
	Video3DFormat                string                 `json:"video_3d_format,omitempty"`
	PreferredMetadataLanguage    string                 `json:"preferred_metadata_language,omitempty"`
	PreferredMetadataCountryCode string                 `json:"preferred_metadata_country_code,omitempty"`
}

type SubtitlesLyricsInput struct {
	Action              string   `json:"action" jsonschema:"Subtitle or lyric action"`
	ItemID              string   `json:"item_id,omitempty" jsonschema:"32-hex item ID (omit on preview_remote_*, fallback_fonts, batch_download_subtitles)"`
	ItemIDs             []string `json:"item_ids,omitempty" jsonschema:"Video IDs for batch_download_subtitles (max 25)"`
	Language            string   `json:"language,omitempty" jsonschema:"Language code (en/eng, default en)"`
	IsPerfectMatch      *bool    `json:"is_perfect_match,omitempty" jsonschema:"Exact hash-match filter"`
	ExcludeAITranslated *bool    `json:"exclude_ai_translated,omitempty" jsonschema:"Skip AI/machine translations"`
	SubtitleID          string   `json:"subtitle_id,omitempty" jsonschema:"Remote ID from search_subtitles"`
	LyricID             string   `json:"lyric_id,omitempty" jsonschema:"Remote ID from search_lyrics"`
	SubtitleIndex       *int     `json:"subtitle_index,omitempty" jsonschema:"0-based stream index (get_subtitle, delete_subtitle)"`
	MediaSourceID       string   `json:"media_source_id,omitempty" jsonschema:"Media source ID for get_subtitle"`
	StartSeconds        *int     `json:"start_seconds,omitempty" jsonschema:"Start seconds for get_subtitle (defaults end +120s)"`
	EndSeconds          *int     `json:"end_seconds,omitempty" jsonschema:"End seconds for get_subtitle"`
	StartPositionTicks  *int64   `json:"start_position_ticks,omitempty" jsonschema:"Start ticks"`
	EndPositionTicks    *int64   `json:"end_position_ticks,omitempty" jsonschema:"End ticks"`
	SubtitleData        string   `json:"subtitle_data,omitempty" jsonschema:"Base64 subtitle for upload_subtitle (at most 20 MiB)"`
	SubtitleFormat      string   `json:"subtitle_format,omitempty" jsonschema:"ass, mks, sami, smi, srt, ssa, sub, sup, or vtt"`
	SubtitleLanguage    string   `json:"subtitle_language,omitempty" jsonschema:"ISO 639-2 code for upload_subtitle (default eng)"`
	IsForced            *bool    `json:"is_forced,omitempty" jsonschema:"Forced flag"`
	IsHearingImpaired   *bool    `json:"is_hearing_impaired,omitempty" jsonschema:"SDH flag"`
	FileName            string   `json:"file_name,omitempty" jsonschema:".lrc/.txt name for upload_lyrics"`
	LyricData           string   `json:"lyric_data,omitempty" jsonschema:"Text or base64 lyrics"`
	Confirm             *bool    `json:"confirm,omitempty" jsonschema:"Leave unset so the user is asked to confirm delete_subtitle, delete_lyrics, or batch_download_subtitles; never set true before CONFIRMATION REQUIRED"`
}

type ImagesInput struct {
	Action              string `json:"action" jsonschema:"Image action"`
	ItemID              string `json:"item_id" jsonschema:"32-hex Jellyfin item ID (not a title; from jellyfin_search or jellyfin_browse when find-media is enabled)"`
	ImageType           string `json:"image_type,omitempty" jsonschema:"Slot (Primary=poster or episode thumbnail, Art=clearart, Logo=clearlogo, Thumb=landscape; pass Primary for posters; omit on list/remote_list for all types; default Primary, or Backdrop on reorder)"`
	Provider            string `json:"provider_name,omitempty" jsonschema:"Exact provider for remote_list (TheMovieDb, FanArt, TheTVDB; pass FanArt for fanart.tv; never substitute another provider; omit for all)"`
	IncludeAllLanguages *bool  `json:"include_all_languages,omitempty" jsonschema:"Include non-server languages on remote_list (default false returns server language + textless)"`
	StartIndex          *int   `json:"start_index,omitempty" jsonschema:"0-based paging offset for remote_list"`
	Limit               int    `json:"limit,omitempty" jsonschema:"Max remote_list items (1-500, default 25)"`
	ImageURL            string `json:"image_url,omitempty" jsonschema:"HTTP(S) URL for remote_download"`
	ImageIndex          *int   `json:"image_index,omitempty" jsonschema:"0-based slot index: required source on reorder (with new_index); default 0 on get_url, get_image, delete; target slot on indexed upload"`
	NewIndex            *int   `json:"new_index,omitempty" jsonschema:"Required 0-based target slot index for reorder"`
	MaxWidth            *int   `json:"max_width,omitempty" jsonschema:"Max pixel width for get_url or get_image (get_image default 512, max 2048)"`
	MaxHeight           *int   `json:"max_height,omitempty" jsonschema:"Max pixel height for get_url or get_image"`
	Quality             *int   `json:"quality,omitempty" jsonschema:"Optional quality 1-100 for get_url/get_image (omit unless requested)"`
	Format              string `json:"format,omitempty" jsonschema:"Render format for get_url or get_image (Svg is get_url only)"`
	Tag                 string `json:"tag,omitempty" jsonschema:"Omit to auto-fill current ImageTag on get_url"`
	ImageData           string `json:"image_data,omitempty" jsonschema:"Base64 image for upload (JPEG/PNG/WebP/GIF/BMP, at most 20 MiB)"`
	Confirm             *bool  `json:"confirm,omitempty" jsonschema:"Leave unset so the user is asked to confirm delete; never set true before CONFIRMATION REQUIRED"`
}

type DevicesInput struct {
	Action       string   `json:"action" jsonschema:"Device or API key action"`
	DeviceID     string   `json:"device_id,omitempty" jsonschema:"Device ID from list for get, rename, or delete"`
	DeviceIDs    []string `json:"device_ids,omitempty" jsonschema:"Multiple device IDs from list for batch delete"`
	NewName      string   `json:"new_name,omitempty" jsonschema:"Custom display name for rename"`
	UserID       string   `json:"user_id,omitempty" jsonschema:"Username or user ID filter for list"`
	Name         string   `json:"name,omitempty" jsonschema:"Case-insensitive device, custom-name, or app substring filter for list"`
	Key          string   `json:"key,omitempty" jsonschema:"Full API key token or masked last-4 tail (...XXXX) for revoke_api_key"`
	AppName      string   `json:"app_name,omitempty" jsonschema:"Application name for create_api_key or revoke_api_key (case-insensitive on revoke)"`
	DateCreated  string   `json:"date_created,omitempty" jsonschema:"Creation timestamp selector from api_keys when duplicate app_name keys exist on revoke_api_key"`
	Limit        int      `json:"limit,omitempty" jsonschema:"Max devices for list (default 50, max 500)"`
	Days         *int     `json:"days,omitempty" jsonschema:"Active within N days for list (default 30 when user_id and inactive_days are unset; 0 lists all registered devices including undated)"`
	InactiveDays *int     `json:"inactive_days,omitempty" jsonschema:"Only devices idle at least N days (or with no recorded activity) for list"`
	Confirm      *bool    `json:"confirm,omitempty" jsonschema:"Leave unset so the user is asked to confirm delete, rename, create_api_key, or revoke_api_key; call each gated action with confirm unset first so the server returns CONFIRMATION REQUIRED, and never ask in plain text first"`
}

// --- Server Management ---

type ServerManageInput struct {
	Action   string           `json:"action" jsonschema:"Config, backup, scheduled task, or power action"`
	Key      string           `json:"key,omitempty" jsonschema:"Config target for get_config_section or update_config_section: 'root' (alias 'general', general ServerConfiguration settings from get_config), encoding (alias transcoding), network, branding (LoginDisclaimer, CustomCss, SplashscreenEnabled), metadata, livetv, xbmcmetadata, or database"`
	Config   map[string]any   `json:"config,omitempty" jsonschema:"JSON object of PascalCase fields for update_config_section (update one section or 'root' per call, preview without confirm first; arrays replace the whole list; omit redacted values)"`
	FileName string           `json:"file_name,omitempty" jsonschema:"Backup file_name or path from list_backups for backup_manifest or restore_backup"`
	TaskID   string           `json:"task_id,omitempty" jsonschema:"Task ID, Key, or Name (case-insensitive, such as 'Scan Media Library') for get_task, start_task, stop_task, or set_task_triggers"`
	Triggers []map[string]any `json:"triggers,omitempty" jsonschema:"Array of TaskTriggerInfo objects replacing schedule on set_task_triggers ([] for manual-only). Fields: Type ('DailyTrigger', 'WeeklyTrigger', 'IntervalTrigger', 'StartupTrigger'), DayOfWeek ('Sunday'..'Saturday' on WeeklyTrigger), TimeOfDayTicks (0..863999999999 or '04:00'), IntervalTicks (>0 ticks or '12h'), optional MaxRuntimeTicks (>0 ticks or '2h'; 1h is 36000000000, 2h is 72000000000)"`
	Confirm  *bool            `json:"confirm,omitempty" jsonschema:"Leave unset so the user is asked to confirm update_config_section, restore_backup, stop_task, set_task_triggers, restart, or shutdown; never set true before CONFIRMATION REQUIRED"`
}

// TaskTriggerEntry is a validated, normalized scheduled-task trigger for POST /ScheduledTasks/{id}/Triggers.
type TaskTriggerEntry struct {
	Type            string `json:"Type"`
	TimeOfDayTicks  *int64 `json:"TimeOfDayTicks,omitempty"`
	IntervalTicks   *int64 `json:"IntervalTicks,omitempty"`
	DayOfWeek       string `json:"DayOfWeek,omitempty"`
	MaxRuntimeTicks *int64 `json:"MaxRuntimeTicks,omitempty"`
}

// ToMap converts the trigger into the PascalCase map expected by Jellyfin's /ScheduledTasks endpoint.
func (t TaskTriggerEntry) ToMap() map[string]any {
	out := map[string]any{"Type": t.Type}
	if t.TimeOfDayTicks != nil {
		out["TimeOfDayTicks"] = *t.TimeOfDayTicks
	}
	if t.IntervalTicks != nil {
		out["IntervalTicks"] = *t.IntervalTicks
	}
	if t.DayOfWeek != "" {
		out["DayOfWeek"] = t.DayOfWeek
	}
	if t.MaxRuntimeTicks != nil {
		out["MaxRuntimeTicks"] = *t.MaxRuntimeTicks
	}
	return out
}

// --- Item Extras ---

type ItemExtrasInput struct {
	Action              string   `json:"action" jsonschema:"Extra, playback diagnostic, or web download_link"`
	ItemID              string   `json:"item_id" jsonschema:"32-hex item ID from search/browse/tv_shows (on theme_songs/theme_videos, pass the Series ID directly if a season or episode is absent)"`
	UserID              string   `json:"user_id,omitempty" jsonschema:"Username or user ID (defaults to connected user)"`
	MaxStreamingBitrate *int64   `json:"max_streaming_bitrate,omitempty" jsonschema:"Bitrate cap in bps for playback_info (8000000 = 8 Mbps)"`
	AudioStreamIndex    *int     `json:"audio_stream_index,omitempty" jsonschema:"Container-wide MediaStreams audio Index for playback_info"`
	SubtitleStreamIndex *int     `json:"subtitle_stream_index,omitempty" jsonschema:"Container-wide MediaStreams subtitle Index for playback_info (-1 turns off)"`
	MediaSourceID       string   `json:"media_source_id,omitempty" jsonschema:"MediaSourceId for playback_info"`
	MaxAudioChannels    *int     `json:"max_audio_channels,omitempty" jsonschema:"Max audio channels for playback_info"`
	EnableDirectPlay    *bool    `json:"enable_direct_play,omitempty" jsonschema:"Leave unset (true); set false only to test disabling direct play"`
	EnableDirectStream  *bool    `json:"enable_direct_stream,omitempty" jsonschema:"Leave unset (true); set false to test disabling stream copy (remux)"`
	EnableTranscoding   *bool    `json:"enable_transcoding,omitempty" jsonschema:"Leave unset (true); set false to test disabling transcoding"`
	InheritFromParent   *bool    `json:"inherit_from_parent,omitempty" jsonschema:"Set true on theme_songs or theme_videos to inherit parent series/season themes"`
	ExtraType           string   `json:"extra_type,omitempty" jsonschema:"Case-insensitive ExtraType filter (DeletedScene, Featurette, BehindTheScenes, Interview, Clip, Scene, Short, Sample, Trailer)"`
	SegmentTypes        []string `json:"segment_types,omitempty" jsonschema:"MediaSegmentType filter for segments (Intro, Outro, Recap, Preview, Commercial)"`
}

// --- Analytics & Playback Statistics ---

type AnalyticsInput struct {
	Action            string `json:"action" jsonschema:"library_stats, library_size, size_report, codec_report, never_played, recently_added, or duplicate_check"`
	ParentID          string `json:"parent_id,omitempty" jsonschema:"Library name or 32-hex library, Series, Season, or folder ID"`
	Type              string `json:"type,omitempty" jsonschema:"Comma-separated types (library_size: Movie,Episode,Audio,MusicVideo,Video,AudioBook,Book; codec_report default Movie; size_report default Series or Movie)"`
	Is4K              *bool  `json:"is_4k,omitempty" jsonschema:"4K only (true)"`
	IsHD              *bool  `json:"is_hd,omitempty"`
	MinWidth          *int   `json:"min_width,omitempty"`
	Years             string `json:"years,omitempty" jsonschema:"Comma-separated years"`
	Genres            string `json:"genres,omitempty" jsonschema:"Pipe/comma = OR"`
	IsPlayed          *bool  `json:"is_played,omitempty" jsonschema:"Connected-user played filter (omit on never_played)"`
	HasSubtitles      *bool  `json:"has_subtitles,omitempty"`
	SubtitleLanguages string `json:"subtitle_languages,omitempty" jsonschema:"Subtitle ISO codes (12+)"`
	VideoCodec        string `json:"video_codec,omitempty" jsonschema:"Video codec filter on library_size, size_report, or codec_report (h264, hevc, av1)"`
	VideoRange        string `json:"video_range,omitempty" jsonschema:"HDR/SDR filter on library_size, size_report, or codec_report (HDR, DOVI, HDR10, HDR10Plus, HLG, SDR)"`
	Limit             int    `json:"limit,omitempty" jsonschema:"Max rows (1-500): size_report (25), never_played/recently_added/duplicate_check (50), filtered codec_report (500)"`
	Days              int    `json:"days,omitempty" jsonschema:"Lookback days from local midnight for recently_added (1-3650, default 30)"`
	UserID            string `json:"user_id,omitempty" jsonschema:"Username/ID for never_played only (single user, not household)"`
}

type PlaybackStatsInput struct {
	Action       string   `json:"action" jsonschema:"played_status (one title across all users), playback_history (completed/marked-played history with played_at and device; user_id='all' as admin), most_played (all-time lifetime ranking), or unwatched_by_all (unstarted/unwatched items)"`
	UserID       string   `json:"user_id,omitempty" jsonschema:"Username/ID for playback_history (omit for connected user; 'all' as admin only for whole household; omit on played_status)"`
	UserIDs      []string `json:"user_ids,omitempty" jsonschema:"Subset of usernames/IDs for most_played or unwatched_by_all"`
	ItemID       string   `json:"item_id,omitempty" jsonschema:"Item title or ID for played_status or playback_history"`
	ParentID     string   `json:"parent_id,omitempty" jsonschema:"Library name or ID (not on played_status)"`
	Type         string   `json:"type,omitempty" jsonschema:"Item type (Series invalid on playback_history; default Movie on most_played/unwatched_by_all)"`
	Genres       string   `json:"genres,omitempty" jsonschema:"Comma/pipe genres for most_played or unwatched_by_all"`
	Is4K         *bool    `json:"is_4k,omitempty" jsonschema:"Filter 4K on most_played or unwatched_by_all"`
	IsHD         *bool    `json:"is_hd,omitempty" jsonschema:"Filter HD on most_played or unwatched_by_all"`
	SortBy       string   `json:"sort_by,omitempty" jsonschema:"unwatched_by_all order: DateCreated, CommunityRating, CriticRating, PremiereDate, or SortName"`
	MinDate      string   `json:"min_date,omitempty" jsonschema:"Start date (YYYY-MM-DD or RFC 3339, server TZ) for playback_history"`
	MaxDate      string   `json:"max_date,omitempty" jsonschema:"End date (YYYY-MM-DD or RFC 3339, server TZ) for playback_history"`
	Limit        int      `json:"limit,omitempty" jsonschema:"Max rows (1-500): 50 history/unwatched, 25 most_played"`
	VerifiedOnly *bool    `json:"verified_only,omitempty" jsonschema:"playback_history: require activity-log stop event (default true)"`
}
