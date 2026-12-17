package jellyfin

// Jellyfin uses .NET ticks (100-nanosecond intervals) for durations.
const (
	TicksPerSecond int64 = 10_000_000
	TicksPerMinute int64 = 600_000_000
)

const (
	UnitsPerKilo      int64 = 1_000             // base-10 kilo divisor (bytes→KB, bps→kbps)
	BytesPerDecimalMB int64 = 1_000_000         // base-10 megabyte (10^6 bytes), so a size_mb field is megabytes as labeled
	BytesPerDecimalGB int64 = 1_000_000_000     // base-10 gigabyte (10^9 bytes), so a size_gb field is gigabytes as labeled
	BytesPerDecimalTB int64 = 1_000_000_000_000 // base-10 terabyte (10^12 bytes)
	BytesPerKiB       int64 = 1 << 10           // binary kibibyte (2^10 bytes)
	BytesPerMiB       int64 = 1 << 20           // binary mebibyte (2^20 bytes)
	BytesPerGiB       int64 = 1 << 30           // binary gibibyte (2^30 bytes)
	BytesPerTiB       int64 = 1 << 40           // binary tebibyte (2^40 bytes)
)

// LowStorageThreshold is the free-space threshold (100 GiB) below which
// storage is flagged as low in health checks.
const LowStorageThreshold int64 = 100 * BytesPerGiB

// Truncation lengths for Jellyfin datetime strings.
const (
	DateOnlyLen = 10 // "2006-01-02"
	DateTimeLen = 19 // "2006-01-02T15:04:05"
)

// Go reference-time formats for time.Parse / time.Format.
const (
	DateOnlyFormat = "2006-01-02"
	DateTimeFormat = "2006-01-02T15:04:05"
)

const (
	OverviewMaxLen  = 200 // standard item summaries (search, browse, activity log)
	SummaryMaxLen   = 150 // compact list entries (episodes, plugin descriptions)
	ErrorBodyMaxLen = 500
)

// MaxPeopleInDetail caps the number of cast/crew entries in detail views.
const MaxPeopleInDetail = 15

// Pagination defaults for FetchAllPages and EachPage.
const (
	DefaultPageSize = 200
	DefaultMaxItems = 2000
)

// MaxLimitCap is the upper bound applied to user-supplied limit parameters
// to prevent excessive memory allocation or API abuse.
const MaxLimitCap = 500

// MaxBatchItems caps multi-ID batch actions (delete_item, devices delete,
// playback Play*, metadata batch_update/merge_versions, and user_data).
const MaxBatchItems = 50

// ActivityLogLookback is the max activity log entries to scan for playback verification.
const ActivityLogLookback = 2000

const (
	TokenMaskMinLen  = 8 // tokens this short or shorter show "..." without revealing trailing chars
	TokenRevealChars = 4 // number of trailing chars shown on masked tokens
)

// BackupStaleDays is how old a backup can be before health_check warns.
const BackupStaleDays = 7

// HealthCheckMaxIssues caps how many recent errors, and separately how many
// recent warnings, health_check shows.
const HealthCheckMaxIssues = 5

// log_file limits. A result holds at most LogFileMaxEntries entries and about
// LogFileMaxChars characters, which an MCP client can show in full; each run
// of stack frames in an entry keeps its first LogFileStackFrames frames.
const (
	LogFileDefaultEntries = 100
	LogFileMaxEntries     = 500
	LogFileMaxChars       = 48_000
	LogFileStackFrames    = 3
)

// MaxResponseBodyBytes caps the amount of data read from a single Jellyfin API
// response to prevent unbounded memory allocation (50 MB).
const MaxResponseBodyBytes int64 = 50 * 1024 * 1024

// MaxMessageBytes is the largest JSON-RPC message the server reads, on stdio
// and over HTTP. It covers an upload of 20 MiB as base64, with room for line
// breaks and JSON escaping, plus the request around it, so an oversized upload
// still arrives and is reported as a tool error. A larger message ends a stdio
// session and gets 413 over HTTP.
const MaxMessageBytes = 32 << 20
