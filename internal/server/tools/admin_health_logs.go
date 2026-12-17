package tools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

// logIssueMaxLen bounds a log line in a health check, long enough to keep
// the exception message that follows the logger name.
const logIssueMaxLen = 400

func handleHealthCheck(ctx context.Context, client jf.Client) (*mcp.CallToolResult, *jf.SystemInfoOutput, error) {
	var (
		sysInfo     map[string]any
		tasks       []map[string]any
		plugins     []map[string]any
		logs        []map[string]any
		backups     any
		storageInfo map[string]any
		sysInfoErr  error
		tasksErr    error
		pluginsErr  error
		logsErr     error
		backupsErr  error
		storageErr  error
	)
	var wg sync.WaitGroup
	wg.Add(6)
	go func() { defer wg.Done(); sysInfoErr = client.Get(ctx, "/System/Info", nil, &sysInfo) }()
	go func() { defer wg.Done(); tasksErr = client.Get(ctx, "/ScheduledTasks", nil, &tasks) }()
	go func() { defer wg.Done(); pluginsErr = client.Get(ctx, "/Plugins", nil, &plugins) }()
	go func() { defer wg.Done(); logsErr = client.Get(ctx, "/System/Logs", nil, &logs) }()
	go func() { defer wg.Done(); backupsErr = client.Get(ctx, "/Backup", nil, &backups) }()
	go func() { defer wg.Done(); storageErr = client.Get(ctx, "/System/Info/Storage", nil, &storageInfo) }()
	wg.Wait()

	overallStatus := "ok"
	out := &jf.SystemInfoOutput{Action: "health_check"}

	if sysInfoErr == nil {
		pendingRestart := jf.GetBool(sysInfo, "HasPendingRestart")
		serverSection := &jf.HealthServerSection{
			Version:                 jf.GetString(sysInfo, "Version"),
			ServerName:              jf.GetString(sysInfo, "ServerName"),
			HasPendingRestart:       &pendingRestart,
			MinimumSupportedVersion: jf.MinSupportedVersion.String(),
		}
		if pendingRestart {
			overallStatus = "warnings"
		}
		if v, err := jf.ParseServerVersion(jf.GetString(sysInfo, "Version")); err == nil {
			supp := v.Supported()
			serverSection.Supported = &supp
			if !supp {
				serverSection.Note = fmt.Sprintf("Jellyfin %s is below the minimum supported version %s, so some tools may fail. Upgrade Jellyfin to %s or later.", v, jf.MinSupportedVersion, jf.MinSupportedVersion)
				if overallStatus == "ok" {
					overallStatus = "warnings"
				}
			}
		}
		out.Server = serverSection
	} else {
		out.Server = &jf.HealthServerSection{Error: sysInfoErr.Error()}
	}

	if storageErr == nil {
		storageHealthy := true
		mounts, _ := collectStorageMounts(storageInfo)
		mountSummary := make([]jf.HealthStorageMount, 0, len(mounts))
		for _, m := range mounts {
			paths := make([]string, 0, len(m.Folders))
			for _, sf := range m.Folders {
				paths = append(paths, sf.Path)
			}
			entry := jf.HealthStorageMount{
				DeviceID: m.DeviceID,
				Paths:    paths,
				Free:     jf.FormatByteSize(m.FreeSpace),
			}
			if m.UsedKnown {
				entry.Used = jf.FormatByteSize(m.UsedSpace)
			}
			if m.FreeSpace < jf.LowStorageThreshold {
				entry.LowSpace = true
				storageHealthy = false
			}
			mountSummary = append(mountSummary, entry)
		}
		if !storageHealthy && overallStatus == "ok" {
			overallStatus = "warnings"
		}
		out.Storage = &jf.HealthStorageSection{
			OK:     &storageHealthy,
			Mounts: &mountSummary,
		}
	} else {
		out.Storage = &jf.HealthStorageSection{Error: storageErr.Error()}
	}

	if tasksErr == nil {
		failedTasks := make([]jf.HealthFailedTask, 0)
		cancelledTasks := make([]string, 0)
		runningTasks := make([]string, 0)
		for _, t := range tasks {
			name := jf.GetString(t, "Name")
			state := jf.GetString(t, "State")
			if state == "Running" {
				runningTasks = append(runningTasks, name)
			}
			if le := jf.ToMap(t["LastExecutionResult"]); le != nil {
				status := jf.GetString(le, "Status")
				switch status {
				case "", "Completed", "Aborted":
				case "Cancelled":
					cancelledTasks = append(cancelledTasks, name)
				default:
					item := jf.HealthFailedTask{
						ID:     jf.GetString(t, "Id"),
						Name:   name,
						Status: status,
					}
					if endTime := jf.GetString(le, "EndTimeUtc"); endTime != "" {
						item.EndTime = jf.LocalDateTime(endTime)
					}
					if errMsg := strings.TrimSpace(jf.GetString(le, "ErrorMessage")); errMsg != "" {
						item.ErrorMessage = truncateAtWord(errMsg, logIssueMaxLen)
					}
					failedTasks = append(failedTasks, item)
					if overallStatus == "ok" {
						overallStatus = "warnings"
					}
				}
			}
		}
		tasksSection := &jf.HealthTasksSection{
			Failed:    &failedTasks,
			Running:   &runningTasks,
			Cancelled: cancelledTasks,
		}
		if len(failedTasks) > 0 {
			tasksSection.Note = "Call jellyfin_server with action='get_task' and task_id for full task execution details."
		}
		out.Tasks = tasksSection
	} else {
		out.Tasks = &jf.HealthTasksSection{Error: tasksErr.Error()}
	}

	if pluginsErr == nil {
		needsRestart := make([]string, 0)
		failed := make([]string, 0)
		disabled := make([]string, 0)
		for _, p := range plugins {
			name := jf.GetString(p, "Name")
			version := jf.GetString(p, "Version")
			// Jellyfin's PluginStatus enum carries both spellings of
			// Superseded, and Malfunctioned and NotSupported are the plugins
			// that failed to load.
			switch jf.GetString(p, "Status") {
			case "Restart", "Superseded", "Superceded":
				needsRestart = append(needsRestart, fmt.Sprintf("%s (%s)", name, version))
			case "Malfunctioned", "NotSupported":
				failed = append(failed, fmt.Sprintf("%s (%s)", name, version))
			case "Disabled":
				disabled = append(disabled, name)
			}
		}
		if (len(needsRestart) > 0 || len(failed) > 0) && overallStatus == "ok" {
			overallStatus = "warnings"
		}
		out.Plugins = &jf.HealthPluginsSection{
			NeedsRestart: &needsRestart,
			FailedToLoad: &failed,
			Disabled:     &disabled,
		}
	} else {
		out.Plugins = &jf.HealthPluginsSection{Error: pluginsErr.Error()}
	}

	if logsErr == nil {
		latestLog := newestMainLogFile(logs)
		if latestLog == "" {
			out.RecentLogIssues = &jf.HealthLogIssuesSection{Error: "no server log file (log_*.log) found in /System/Logs"}
			if overallStatus == "ok" {
				overallStatus = "unknown"
			}
		} else {
			params := url.Values{"name": {latestLog}}
			if logContent, err := client.GetRaw(ctx, "/System/Logs/Log", params); err == nil {
				// Errors and warnings are sampled separately, so frequent
				// warnings cannot push the errors out of the sample. An
				// error's sample line carries its exception message.
				entries := jf.ParseServerLog(logContent)
				var newestTime time.Time
				for _, e := range entries {
					if !e.Time.IsZero() && e.Time.After(newestTime) {
						newestTime = e.Time
					}
				}
				var errs, recentErrs, warns []string
				errorsByLogger := make(map[string]int)
				logRedacted := 0
				for _, e := range entries {
					switch {
					case e.IsError():
						redMsg, r := jf.RedactLogCredentials(e.Message())
						logRedacted += r
						sample := truncateAtWord(redMsg, logIssueMaxLen)
						errs = append(errs, sample)
						errorsByLogger[e.Logger()]++
						if newestTime.IsZero() || e.Time.IsZero() || newestTime.Sub(e.Time) <= 24*time.Hour {
							recentErrs = append(recentErrs, sample)
						}
					case e.IsWarning():
						redMsg, r := jf.RedactLogCredentials(e.Message())
						logRedacted += r
						warns = append(warns, truncateAtWord(redMsg, logIssueMaxLen))
					}
				}
				// Set status="errors" only when no structural warning (failed task,
				// failed plugin, low disk, stale backup) is active and an error fell
				// within the last 24h of the log, so older log noise never masks
				// active subsystem warnings.
				if len(recentErrs) > 0 && overallStatus == "ok" {
					overallStatus = "errors"
				}
				warnCount := len(warns)
				errCount := len(errs)
				recentErrCount := len(recentErrs)
				olderErrCount := errCount - recentErrCount
				lastErrList := lastN(errs, jf.HealthCheckMaxIssues)
				lastWarnList := lastN(warns, jf.HealthCheckMaxIssues)
				logIssues := &jf.HealthLogIssuesSection{
					LogFile:             latestLog,
					Warnings:            &warnCount,
					Errors:              &errCount,
					RecentErrors24h:     &recentErrCount,
					OlderErrors:         &olderErrCount,
					LastErrors:          &lastErrList,
					LastWarnings:        &lastWarnList,
					RedactedCredentials: logRedacted,
				}
				if len(errorsByLogger) > 0 {
					logIssues.ErrorsByLogger = errorsByLogger
				}
				out.RecentLogIssues = logIssues
			} else {
				out.RecentLogIssues = &jf.HealthLogIssuesSection{
					LogFile: latestLog,
					Error:   fmt.Sprintf("reading %s failed: %v", latestLog, err),
				}
				if overallStatus == "ok" {
					overallStatus = "unknown"
				}
			}
		}
	} else {
		out.Logs = &jf.HealthErrorSection{Error: logsErr.Error()}
	}

	if backupsErr == nil {
		backupList := jf.ToSlice(backups)
		if len(backupList) > 0 {
			var latestBackup map[string]any
			var latestCreated time.Time
			var fallbackDate string
			for _, b := range backupList {
				bm := jf.ToMap(b)
				if bm == nil {
					continue
				}
				rawDate := jf.GetString(bm, "DateCreated")
				if fallbackDate == "" && rawDate != "" {
					fallbackDate = rawDate
				}
				if created, ok := jf.ParseTime(rawDate); ok && (latestBackup == nil || created.After(latestCreated)) {
					latestCreated = created
					latestBackup = bm
				}
			}
			if latestBackup != nil {
				backupHealthy := true
				latestBackupDate := jf.GetString(latestBackup, "DateCreated")
				ageDays := int(time.Since(latestCreated).Hours() / 24)
				if ageDays > jf.BackupStaleDays {
					backupHealthy = false
					if overallStatus == "ok" {
						overallStatus = "warnings"
					}
				}
				out.Backups = &jf.HealthBackupsSection{
					OK:                  &backupHealthy,
					LastBackup:          jf.LocalDate(latestBackupDate),
					LastBackupAgeDays:   &ageDays,
					BackupServerVersion: jf.GetString(latestBackup, "ServerVersion"),
				}
			} else {
				out.Backups = &jf.HealthBackupsSection{
					Error: fmt.Sprintf("unreadable DateCreated %q on backup entry", fallbackDate),
				}
				if overallStatus == "ok" {
					overallStatus = "unknown"
				}
			}
		} else {
			noBackupsOK := false
			out.Backups = &jf.HealthBackupsSection{OK: &noBackupsOK, Note: "no backups found"}
			if overallStatus == "ok" {
				overallStatus = "warnings"
			}
		}
	} else {
		out.Backups = &jf.HealthBackupsSection{Error: fmt.Sprintf("listing backups failed: %v", backupsErr)}
	}

	// Any section whose request failed sets status unknown rather than ok,
	// because what failed was not checked.
	for _, err := range []error{sysInfoErr, storageErr, tasksErr, pluginsErr, logsErr, backupsErr} {
		if err != nil && overallStatus == "ok" {
			overallStatus = "unknown"
		}
	}
	out.Status = overallStatus
	out.ActionScope = fmt.Sprintf("Health check, status %s", overallStatus)
	return nil, out, nil
}

func handleLogsList(ctx context.Context, client jf.Client, args jf.SystemInfoInput) (*mcp.CallToolResult, *jf.SystemInfoOutput, error) {
	var logs []map[string]any
	if err := client.Get(ctx, "/System/Logs", nil, &logs); err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	logType := strings.ToLower(args.LogType)
	if logType == "" {
		logType = "main"
	}
	if !slices.Contains([]string{"main", "ffmpeg", "all"}, logType) {
		return jf.ErrResult("log_type %q is not valid. Use main, ffmpeg, or all.", args.LogType), nil, nil
	}
	var mainCount, ffmpegCount int
	entries := make([]jf.LogFileSummary, 0, len(logs))
	for _, l := range logs {
		name := jf.GetString(l, "Name")
		isMain := strings.HasPrefix(name, "log_") && strings.HasSuffix(name, ".log")
		isFFmpeg := strings.HasPrefix(name, "FFmpeg")
		if isMain {
			mainCount++
		}
		if isFFmpeg {
			ffmpegCount++
		}
		switch logType {
		case "main":
			if !isMain {
				continue
			}
		case "ffmpeg":
			if !isFFmpeg {
				continue
			}
		}
		entries = append(entries, jf.LogFileSummary{
			Name:         name,
			DateModified: jf.LocalDateTime(jf.GetString(l, "DateModified")),
			Size:         jf.GetInt64(l, "Size"),
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		return jf.NewerFirst(entries[i].DateModified, entries[j].DateModified)
	})
	totalMatched := len(entries)
	limit := jf.ClampInt(args.Limit, 25, jf.MaxLimitCap)
	if len(entries) > limit {
		entries = entries[:limit]
	}
	shown := len(entries)
	header := fmt.Sprintf("Log files (%d main, %d ffmpeg", mainCount, ffmpegCount)
	otherCount := len(logs) - mainCount - ffmpegCount
	if otherCount > 0 {
		header += fmt.Sprintf(", %d other", otherCount)
	}
	header += fmt.Sprintf(", showing %d with type=%s)", shown, logType)
	return nil, &jf.SystemInfoOutput{
		Action:      "logs",
		ActionScope: header,
		TotalCount:  &totalMatched,
		Shown:       &shown,
		LogFiles:    &entries,
	}, nil
}

func newestMainLogFile(logs []map[string]any) string {
	var bestName string
	var bestTime time.Time
	var bestRaw string
	for _, l := range logs {
		name := jf.GetString(l, "Name")
		if !strings.HasPrefix(name, "log_") || !strings.HasSuffix(name, ".log") {
			continue
		}
		rawDate := jf.GetString(l, "DateModified")
		if t, ok := jf.ParseTime(rawDate); ok {
			if bestName == "" || bestTime.IsZero() || t.After(bestTime) {
				bestName = name
				bestTime = t
				bestRaw = rawDate
			}
		} else if bestTime.IsZero() && (bestName == "" || rawDate > bestRaw) {
			bestName = name
			bestRaw = rawDate
		}
	}
	return bestName
}

// handleLogFile reads one server log as entries and returns the newest that
// match the filters, as many as the limit and the size budget allow, oldest
// first. When entries are left out, the result gives the max_date that reaches
// them.
func handleLogFile(ctx context.Context, client jf.Client, args jf.SystemInfoInput) (*mcp.CallToolResult, *jf.SystemInfoOutput, error) {
	if args.Name == "" {
		return jf.ErrResult("name is required for log_file. Call action='logs' first (with log_type='ffmpeg' or 'all' for FFmpeg transcode logs) to get valid log file names."), nil, nil
	}
	severity := strings.ToLower(args.Severity)
	if severity == "" {
		severity = "all"
	}
	if !slices.Contains([]string{"all", "warn", "error", "warn+error"}, severity) {
		return jf.ErrResult("severity %q is not valid for log_file. Use all, warn, error, or warn+error.", args.Severity), nil, nil
	}
	var filters []string
	if severity != "all" {
		filters = append(filters, "severity "+severity)
	}
	var minT, maxT time.Time
	if args.MinDate != "" {
		t, _, err := parseDateArg("min_date", args.MinDate)
		if err != nil {
			return jf.ErrResult("%v", err), nil, nil
		}
		minT = t
		filters = append(filters, "since "+args.MinDate)
	}
	if args.MaxDate != "" {
		t, err := parseMaxDateArg("max_date", args.MaxDate)
		if err != nil {
			return jf.ErrResult("%v", err), nil, nil
		}
		maxT = t
		filters = append(filters, "until "+args.MaxDate)
	}
	if !minT.IsZero() && !maxT.IsZero() && minT.After(maxT) {
		return jf.ErrResult("min_date (%s) is later than max_date (%s)", args.MinDate, args.MaxDate), nil, nil
	}
	contains := strings.TrimSpace(args.Contains)
	if contains != "" {
		filters = append(filters, fmt.Sprintf("containing %q", contains))
	}

	content, err := client.GetRaw(ctx, "/System/Logs/Log", url.Values{"name": {args.Name}})
	if err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
			return jf.ErrResultWithHint("Call jellyfin_system_info with action='logs' (and log_type='ffmpeg' or 'all' for FFmpeg logs) to list available log file names.", "No log file named %q exists on the server.", args.Name), nil, nil
		}
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	parsedEntries := jf.ParseServerLog(content)
	if isHeaderlessLog(parsedEntries) {
		txt := renderHeaderlessLogFileText(args.Name, content, severity, args.MinDate, args.MaxDate, contains, args.Limit)
		return nil, &jf.SystemInfoOutput{Action: "log_file", Message: txt}, nil
	}
	needle := strings.ToLower(contains)
	var matches []jf.LogEntry
	untimed := 0
	for _, e := range parsedEntries {
		switch {
		case severity == "warn" && !e.IsWarning(),
			severity == "error" && !e.IsError(),
			severity == "warn+error" && !e.IsWarning() && !e.IsError():
			continue
		}
		if !minT.IsZero() || !maxT.IsZero() {
			if e.Time.IsZero() {
				untimed++
				continue
			}
			if (!minT.IsZero() && e.Time.Before(minT)) || (!maxT.IsZero() && e.Time.After(maxT)) {
				continue
			}
		}
		if needle != "" && !strings.Contains(strings.ToLower(e.Header+"\n"+strings.Join(e.Detail, "\n")), needle) {
			continue
		}
		matches = append(matches, e)
	}

	scope := ""
	if len(filters) > 0 {
		scope = " (" + strings.Join(filters, ", ") + ")"
	}
	untimedNote := ""
	if untimed > 0 {
		untimedNote = fmt.Sprintf(" %d %s no time in the layout Jellyfin writes by default, so the date filters left %s out.", untimed, plural(untimed, "entry has", "entries have"), plural(untimed, "it", "them"))
	}
	if len(matches) == 0 {
		noMatchMsg := fmt.Sprintf("Log file '%s'%s: no entries match.%s", args.Name, scope, untimedNote)
		zero := 0
		return nil, &jf.SystemInfoOutput{
			Action:     "log_file",
			TotalCount: &zero,
			Shown:      &zero,
			Message:    noMatchMsg,
		}, nil
	}
	limit := jf.ClampInt(args.Limit, jf.LogFileDefaultEntries, jf.LogFileMaxEntries)
	var shown []string
	redactedTotal := 0
	size, oldest, full := 0, len(matches), false
	for i := len(matches) - 1; i >= 0 && len(shown) < limit; i-- {
		redText, rCount := jf.RedactLogCredentials(matches[i].Text(jf.LogFileStackFrames))
		text := jf.Truncate(redText, jf.LogFileMaxChars)
		textRunes := utf8.RuneCountInString(text)
		if len(shown) > 0 && size+textRunes > jf.LogFileMaxChars {
			full = true
			break
		}
		redactedTotal += rCount
		shown = append(shown, text)
		size += textRunes + 1
		oldest = i
	}
	slices.Reverse(shown)
	msg := fmt.Sprintf("Log file '%s'%s: %d %s; showing the newest %d, oldest first.", args.Name, scope, len(matches), plural(len(matches), "entry matches", "entries match"), len(shown))
	if left := oldest; left > 0 {
		why := fmt.Sprintf("the limit is %d", limit)
		if full {
			why = "more would not fit in one result"
		}
		msg += fmt.Sprintf(" The %d earlier %s left out because %s.", left, plural(left, "entry is", "entries are"), why)
		if t := matches[oldest].Time; !t.IsZero() {
			msg += fmt.Sprintf(" To read them, call again with max_date=%s, one millisecond before the oldest entry shown.", t.Add(-time.Millisecond).In(time.Local).Format("2006-01-02T15:04:05.000Z07:00"))
		}
	}
	if redactedTotal > 0 {
		msg += fmt.Sprintf(" %d credential %s redacted.", redactedTotal, plural(redactedTotal, "value", "values"))
	}
	fullMsg := msg + untimedNote + "\n\n" + strings.Join(shown, "\n")
	tot := len(matches)
	shownCount := len(shown)
	return nil, &jf.SystemInfoOutput{
		Action:      "log_file",
		ActionScope: msg,
		TotalCount:  &tot,
		Shown:       &shownCount,
		Message:     fullMsg,
	}, nil
}

func lastN(s []string, n int) []string {
	if len(s) > n {
		s = s[len(s)-n:]
	}
	return append([]string{}, s...)
}

func isHeaderlessLog(entries []jf.LogEntry) bool {
	if len(entries) == 0 {
		return false
	}
	for _, e := range entries {
		if e.Level != "" {
			return false
		}
	}
	return true
}

func isFFmpegProgressLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	return (strings.HasPrefix(trimmed, "frame=") && strings.Contains(trimmed, "fps=")) ||
		(strings.HasPrefix(trimmed, "size=") && strings.Contains(trimmed, "bitrate=") && strings.Contains(trimmed, "speed="))
}

func renderHeaderlessLogFileText(logName, content, severity, minDate, maxDate, contains string, rawLimit int) string {
	rawLines := strings.Split(strings.TrimRight(content, "\r\n"), "\n")
	cleaned := make([]string, 0, len(rawLines))
	droppedProgress := 0
	for _, l := range rawLines {
		l = strings.TrimRight(l, "\r")
		if isFFmpegProgressLine(l) {
			droppedProgress++
			continue
		}
		cleaned = append(cleaned, l)
	}
	var notes []string
	if severity != "all" || minDate != "" || maxDate != "" {
		notes = append(notes, "This log has no Jellyfin [LVL] timestamp headers (such as an FFmpeg transcode log), so severity and min_date/max_date filters do not apply.")
	}
	if droppedProgress > 0 {
		notes = append(notes, fmt.Sprintf("Omitted %d FFmpeg frame=/progress status %s.", droppedProgress, plural(droppedProgress, "line", "lines")))
	}
	limit := jf.ClampInt(rawLimit, jf.LogFileDefaultEntries, jf.LogFileMaxEntries)

	needle := strings.ToLower(strings.TrimSpace(contains))
	if needle != "" {
		const ctxRadius = 2
		keep := make([]bool, len(cleaned))
		matchLines := 0
		for i, l := range cleaned {
			if strings.Contains(strings.ToLower(l), needle) {
				matchLines++
				for j := max(0, i-ctxRadius); j <= min(len(cleaned)-1, i+ctxRadius); j++ {
					keep[j] = true
				}
			}
		}
		if matchLines == 0 {
			header := fmt.Sprintf("Log file '%s' (headerless log, containing %q): no lines match.", logName, contains)
			if len(notes) > 0 {
				header += " " + strings.Join(notes, " ")
			}
			return header
		}
		var blocks []string
		inBlock := false
		var cur []string
		for i, l := range cleaned {
			if keep[i] {
				inBlock = true
				cur = append(cur, l)
			} else if inBlock {
				blocks = append(blocks, strings.Join(cur, "\n"))
				cur = nil
				inBlock = false
			}
		}
		if len(cur) > 0 {
			blocks = append(blocks, strings.Join(cur, "\n"))
		}
		var shown []string
		size, omittedBlocks := 0, 0
		redactedTotal := 0
		for i := len(blocks) - 1; i >= 0; i-- {
			if len(shown) >= limit {
				omittedBlocks = i + 1
				break
			}
			redBlock, r := jf.RedactLogCredentials(blocks[i])
			text := jf.Truncate(redBlock, jf.LogFileMaxChars)
			rLen := utf8.RuneCountInString(text)
			if len(shown) > 0 && size+rLen > jf.LogFileMaxChars {
				omittedBlocks = i + 1
				break
			}
			redactedTotal += r
			shown = append(shown, text)
			size += rLen + 5
		}
		slices.Reverse(shown)
		if omittedBlocks > 0 {
			notes = append(notes, fmt.Sprintf("[... %d earlier matching %s omitted to keep the newest matches at the tail ...]", omittedBlocks, plural(omittedBlocks, "section", "sections")))
		}
		if redactedTotal > 0 {
			notes = append(notes, fmt.Sprintf("%d credential %s redacted.", redactedTotal, plural(redactedTotal, "value", "values")))
		}
		header := fmt.Sprintf("Log file '%s' (headerless log, containing %q): %d matching %s in %d %s.", logName, contains, matchLines, plural(matchLines, "line", "lines"), len(blocks), plural(len(blocks), "section", "sections"))
		if len(notes) > 0 {
			header += " " + strings.Join(notes, " ")
		}
		return header + "\n\n" + strings.Join(shown, "\n...\n")
	}

	// Tail mode for headerless logs: keep up to the first 15 setup/command-line
	// lines plus the newest tail lines so the failure at the end is never cut off.
	const headKeep = 15
	tailLimit := max(limit, 120)
	var selected []string
	omittedMiddle := 0
	if len(cleaned) <= headKeep+tailLimit {
		selected = cleaned
	} else {
		tailStart := len(cleaned) - tailLimit
		omittedMiddle = tailStart - headKeep
		selected = append(selected, cleaned[:headKeep]...)
		selected = append(selected, fmt.Sprintf("... [%d middle lines omitted so the log tail is preserved] ...", omittedMiddle))
		selected = append(selected, cleaned[tailStart:]...)
	}
	var shown []string
	size := 0
	cutEarlier := 0
	redactedTotal := 0
	for i := len(selected) - 1; i >= 0; i-- {
		redLine, r := jf.RedactLogCredentials(selected[i])
		rLen := utf8.RuneCountInString(redLine)
		if len(shown) > 0 && size+rLen+1 > jf.LogFileMaxChars {
			cutEarlier = i + 1
			break
		}
		redactedTotal += r
		shown = append(shown, redLine)
		size += rLen + 1
	}
	slices.Reverse(shown)
	if cutEarlier > 0 {
		shown = append([]string{fmt.Sprintf("... [%d earlier lines omitted to fit the %d-character budget] ...", cutEarlier, jf.LogFileMaxChars)}, shown...)
	}
	if redactedTotal > 0 {
		notes = append(notes, fmt.Sprintf("%d credential %s redacted.", redactedTotal, plural(redactedTotal, "value", "values")))
	}
	header := fmt.Sprintf("Log file '%s' (headerless log, %d non-progress %s; showing tail with setup header).", logName, len(cleaned), plural(len(cleaned), "line", "lines"))
	if len(notes) > 0 {
		header += " " + strings.Join(notes, " ")
	}
	return header + "\n\n" + strings.Join(shown, "\n")
}
