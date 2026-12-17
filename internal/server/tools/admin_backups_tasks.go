package tools

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

func handleServerListBackups(ctx context.Context, client jf.Client) *mcp.CallToolResult {
	var backups []backupArchiveDTO
	if err := client.Get(ctx, "/Backup", nil, &backups); err != nil {
		return apiErr("list backups", err)
	}
	return jf.TextResult(formatBackupListResult(backups))
}

func handleServerBackupManifest(ctx context.Context, client jf.Client, args jf.ServerManageInput) *mcp.CallToolResult {
	fileName := strings.TrimSpace(args.FileName)
	if fileName == "" {
		return jf.ErrResult("file_name is required for backup_manifest. Use 'list_backups' to find backups.")
	}
	manifest, errRes := fetchBackupManifest(ctx, client, fileName)
	if errRes != nil {
		return errRes
	}
	return jf.TextResult(fmt.Sprintf("Backup %s (section meanings: database holds users, play state, and settings; metadata holds artwork and NFOs; subtitles holds subtitle files; trickplay holds seek thumbnails; media files are never included):\n\n%s", fileName, jf.FormatJSON(manifest)))
}

func handleServerCreateBackup(ctx context.Context, client jf.Client) *mcp.CallToolResult {
	body := map[string]any{
		"Metadata":  true,
		"Trickplay": true,
		"Subtitles": true,
		"Database":  true,
	}
	var rawManifest *backupArchiveDTO
	if err := client.Post(ctx, "/Backup/Create", nil, body, &rawManifest); err != nil {
		if jf.OutcomeUnknown(err) {
			return jf.ErrResult("Backup creation ended with an unknown outcome (%v): Jellyfin's /Backup/Create runs synchronously and may still be writing the archive in the background. Do not call create_backup again right now, or a second backup will start; check 'list_backups' after a few minutes to see when the archive finishes.", err)
		}
		return apiErr("create backup", err)
	}
	if rawManifest == nil {
		return jf.TextResult("Backup completed (full server-data backup covering database, metadata, subtitles, and trickplay; media files are not included, partial backups are only available in Jellyfin's Dashboard -> Backups, and Jellyfin has no scheduled backup option). Use 'list_backups' to inspect the archive path.")
	}
	return jf.TextResult(fmt.Sprintf("Backup completed (synchronous full server-data backup finished; database holds users/play state/settings, metadata holds artwork/NFOs, subtitles holds extracted subtitles, and trickplay holds seek thumbnails; media files are not included, partial backups are only available in Jellyfin's Dashboard -> Backups, and Jellyfin has no scheduled backup option):\n\n%s", jf.FormatJSON(rawManifest.toView())))
}

func handleServerRestoreBackup(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.ServerManageInput) *mcp.CallToolResult {
	manifest, errRes := fetchBackupManifest(ctx, client, args.FileName)
	if errRes != nil {
		return errRes
	}
	warning := formatRestoreBackupWarning(ctx, client, args.FileName, manifest)
	if result := jf.DestructiveGate(ctx, req, args.Confirm, warning); result != nil {
		return result
	}
	body := backupRestoreRequest{ArchiveFileName: args.FileName}
	if err := client.PostNoContent(ctx, "/Backup/Restore", nil, body); err != nil {
		return apiErr("restore backup", err)
	}
	return jf.TextResult("Backup restore started. The server restarts and is unavailable until it comes back.")
}

type backupOptionsDTO struct {
	Database  bool `json:"Database"`
	Metadata  bool `json:"Metadata"`
	Subtitles bool `json:"Subtitles"`
	Trickplay bool `json:"Trickplay"`
}

type backupArchiveDTO struct {
	ServerVersion       string           `json:"ServerVersion"`
	BackupEngineVersion string           `json:"BackupEngineVersion"`
	DateCreated         string           `json:"DateCreated"`
	Path                string           `json:"Path"`
	Options             backupOptionsDTO `json:"Options"`
}

type backupRestoreRequest struct {
	ArchiveFileName string `json:"ArchiveFileName"`
}

type backupManifestView struct {
	BackupEngineVersion string   `json:"backup_engine_version"`
	Contents            []string `json:"contents"`
	DateCreated         string   `json:"date_created"`
	FileName            string   `json:"file_name,omitempty"`
	Path                string   `json:"path"`
	ServerVersion       string   `json:"server_version"`
	AgeHours            *int     `json:"age_hours,omitempty"`
	AgeDays             *int     `json:"age_days,omitempty"`
}

func (b backupArchiveDTO) toView() backupManifestView {
	var contents []string
	if b.Options.Database {
		contents = append(contents, "database")
	}
	if b.Options.Metadata {
		contents = append(contents, "metadata")
	}
	if b.Options.Subtitles {
		contents = append(contents, "subtitles")
	}
	if b.Options.Trickplay {
		contents = append(contents, "trickplay")
	}
	return backupManifestView{
		ServerVersion:       b.ServerVersion,
		BackupEngineVersion: b.BackupEngineVersion,
		DateCreated:         jf.LocalDateTime(b.DateCreated),
		FileName:            archiveBaseName(b.Path),
		Path:                b.Path,
		Contents:            contents,
	}
}

func archiveBaseName(p string) string {
	p = strings.TrimRight(p, `/\`)
	if idx := strings.LastIndexAny(p, `/\`); idx >= 0 {
		return p[idx+1:]
	}
	return p
}

func fetchBackupManifest(ctx context.Context, client jf.Client, fileName string) (*backupManifestView, *mcp.CallToolResult) {
	var raw *backupArchiveDTO
	if err := client.Get(ctx, "/Backup/Manifest", url.Values{"path": {fileName}}, &raw); err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
			return nil, jf.ErrResultWithHint("Use 'list_backups' to find backups.", "Jellyfin's backup folder has no file named %q.", fileName)
		}
		return nil, apiErrWithHint("Use 'list_backups' to find backups.", fmt.Sprintf("read the backup %q", fileName), err)
	}
	if raw == nil {
		return nil, jf.ErrResult("%q is not a Jellyfin backup archive.", fileName)
	}
	view := raw.toView()
	return &view, nil
}

func formatBackupListResult(slice []backupArchiveDTO) string {
	if len(slice) == 0 {
		return "Backups (0; Jellyfin creates backups on demand only, with no built-in automatic backup schedule):\n\n[]"
	}
	type parsedBackup struct {
		created time.Time
		ok      bool
		entry   backupManifestView
	}
	parsed := make([]parsedBackup, 0, len(slice))
	now := time.Now()
	for _, item := range slice {
		entry := item.toView()
		t, ok := jf.ParseTime(item.DateCreated)
		if ok {
			hours := now.Sub(t).Hours()
			if hours < 0 {
				hours = 0
			}
			h := int(math.Round(hours))
			d := int(math.Round(hours / 24))
			entry.AgeHours = &h
			entry.AgeDays = &d
		}
		parsed = append(parsed, parsedBackup{created: t, ok: ok, entry: entry})
	}
	sort.SliceStable(parsed, func(i, j int) bool {
		if parsed[i].ok != parsed[j].ok {
			return parsed[i].ok
		}
		return parsed[i].created.After(parsed[j].created)
	})
	entries := make([]backupManifestView, 0, len(parsed))
	for _, p := range parsed {
		entries = append(entries, p.entry)
	}
	newestSummary := ""
	if len(entries) > 0 && entries[0].AgeDays != nil && entries[0].AgeHours != nil {
		if entries[0].FileName != "" {
			newestSummary = fmt.Sprintf("; newest: %s at %s, ~%d days / %d hours ago, contents: [%s]", entries[0].FileName, entries[0].DateCreated, *entries[0].AgeDays, *entries[0].AgeHours, strings.Join(entries[0].Contents, ", "))
		} else {
			newestSummary = fmt.Sprintf("; newest: %s, ~%d days / %d hours ago, contents: [%s]", entries[0].DateCreated, *entries[0].AgeDays, *entries[0].AgeHours, strings.Join(entries[0].Contents, ", "))
		}
		if len(entries[0].Contents) < 4 {
			for i := 1; i < len(entries); i++ {
				if len(entries[i].Contents) == 4 && entries[i].AgeDays != nil {
					newestSummary += fmt.Sprintf("; newest full backup: %s at %s, ~%d days ago", cmp.Or(entries[i].FileName, "archive"), entries[i].DateCreated, *entries[i].AgeDays)
					break
				}
			}
		}
	}
	return fmt.Sprintf("Backups (%d, sorted newest first%s; archive file sizes are not reported by /Backup, so do not estimate sizes; Jellyfin creates backups on demand only with no automatic backup schedule, so state your cadence threshold or ask the user's expected interval before judging currency; call backup_manifest with file_name when asked what a specific backup contains):\n\n%s", len(entries), newestSummary, jf.FormatJSON(entries))
}

func formatRestoreBackupWarning(ctx context.Context, client jf.Client, fileName string, manifest *backupManifestView) string {
	var meta []string
	if manifest.DateCreated != "" {
		meta = append(meta, "created "+manifest.DateCreated)
	}
	if manifest.ServerVersion != "" {
		meta = append(meta, "Jellyfin "+manifest.ServerVersion)
	}
	var replaces string
	if len(manifest.Contents) > 0 {
		replaces = " and replaces current " + strings.Join(manifest.Contents, ", ")
	} else {
		replaces = " and replaces the current server data"
	}
	base := fmt.Sprintf("Restore the server from backup '%s'? The server restarts%s.", fileName, replaces)
	if len(meta) > 0 {
		base = fmt.Sprintf("Restore the server from backup '%s' (%s)? The server restarts%s.", fileName, strings.Join(meta, ", "), replaces)
	}
	var sysInfo map[string]any
	if manifest.ServerVersion != "" && client.Get(ctx, "/System/Info", nil, &sysInfo) == nil {
		if curVer := strings.TrimSpace(jf.GetString(sysInfo, "Version")); curVer != "" && curVer != manifest.ServerVersion {
			base += fmt.Sprintf(" Warning: backup server_version (%s) differs from the running server version (%s).", manifest.ServerVersion, curVer)
		}
	}
	base += activeSessionNote(ctx, client)
	return base
}

func handleServerListTasks(ctx context.Context, client jf.Client) *mcp.CallToolResult {
	var tasks []map[string]any
	if err := client.Get(ctx, "/ScheduledTasks", nil, &tasks); err != nil {
		return apiErr("list scheduled tasks", err)
	}
	return jf.TextResult(formatScheduledTasksList(tasks))
}

func handleServerGetTask(ctx context.Context, client jf.Client, args jf.ServerManageInput) *mcp.CallToolResult {
	taskID := strings.TrimSpace(args.TaskID)
	if taskID == "" {
		return jf.ErrResult("task_id is required for get_task (pass a task ID, Key, or Name from 'list_tasks').")
	}
	task, errRes := resolveScheduledTask(ctx, client, taskID)
	if errRes != nil {
		return errRes
	}
	return jf.TextResult(formatTaskJSON(enrichTaskDetail(task)))
}

func handleServerStartTask(ctx context.Context, client jf.Client, args jf.ServerManageInput) *mcp.CallToolResult {
	taskID := strings.TrimSpace(args.TaskID)
	if taskID == "" {
		return jf.ErrResult("task_id is required for start_task (pass a task ID, Key, or Name from 'list_tasks').")
	}
	task, errRes := resolveScheduledTask(ctx, client, taskID)
	if errRes != nil {
		return errRes
	}
	id := jf.GetString(task, "Id")
	if id == "" {
		id = taskID
	}
	name := jf.GetString(task, "Name")
	if name == "" {
		name = id
	}
	state := jf.GetString(task, "State")
	if state == "Running" || state == "Cancelling" {
		return jf.TextResult(fmt.Sprintf("Task '%s' (task_id='%s') is already %s; call get_task with task_id='%s' to check State, progress, and LastExecutionResult.", name, id, state, id))
	}
	endpoint := fmt.Sprintf("/ScheduledTasks/Running/%s", jf.SanitizeID(id))
	if err := client.PostNoContent(ctx, endpoint, nil, nil); err != nil {
		return apiErr(fmt.Sprintf("start task '%s'", name), err)
	}
	return jf.TextResult(fmt.Sprintf("Task '%s' (task_id='%s') started. Call get_task with task_id='%s' (or list_tasks) to check State, progress, and LastExecutionResult.", name, id, id))
}

func handleServerStopTask(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.ServerManageInput) *mcp.CallToolResult {
	task, errRes := resolveScheduledTask(ctx, client, args.TaskID)
	if errRes != nil {
		return errRes
	}
	id := jf.GetString(task, "Id")
	if id == "" {
		id = args.TaskID
	}
	name := jf.GetString(task, "Name")
	if name == "" {
		name = id
	}
	state := jf.GetString(task, "State")
	if state == "Cancelling" {
		return jf.TextResult(fmt.Sprintf("Cancellation was already requested for task '%s' (state: Cancelling); wait for it to reach Idle. Its automatic schedule stays unchanged.", name))
	}
	if state != "Running" {
		return jf.TextResult(fmt.Sprintf("Task '%s' is not running (state: %s), so there is nothing to stop. Its automatic schedule stays unchanged.", name, state))
	}
	gateWarning := fmt.Sprintf("Stop running task '%s'? This cancels only the current run, discards in-progress work so the next run starts over, and leaves its automatic schedule unchanged.", name)
	if result := jf.DestructiveGate(ctx, req, args.Confirm, gateWarning); result != nil {
		return result
	}
	endpoint := fmt.Sprintf("/ScheduledTasks/Running/%s", jf.SanitizeID(id))
	if err := client.Del(ctx, endpoint, nil); err != nil {
		var after map[string]any
		if gErr := client.Get(ctx, "/ScheduledTasks/"+jf.SanitizeID(id), nil, &after); gErr == nil && len(after) > 0 {
			afterState := jf.GetString(after, "State")
			if afterState != "" && afterState != "Running" {
				return jf.TextResult(fmt.Sprintf("Task '%s' finished before cancellation took effect (state: %s). Its automatic schedule stays unchanged.", name, afterState))
			}
		}
		return apiErr(fmt.Sprintf("stop task '%s'", name), err)
	}
	return jf.TextResult(fmt.Sprintf("Cancellation requested for task '%s' (task_id='%s'). Only the current run stops, in-progress work is lost so the next run starts over, and its automatic schedule stays unchanged. Call get_task with task_id='%s' to check when State reaches Idle.", name, id, id))
}

func prepareServerTaskTriggers(args *jf.ServerManageInput) ([]any, *mcp.CallToolResult) {
	args.TaskID = strings.TrimSpace(args.TaskID)
	if args.TaskID == "" {
		return nil, jf.ErrResult("task_id is required for set_task_triggers (pass a task ID, Key, or Name from 'list_tasks').")
	}
	if args.Triggers == nil {
		return nil, jf.ErrResult("triggers is required for set_task_triggers. Use 'get_task' first to inspect current triggers. Types: DailyTrigger, WeeklyTrigger, IntervalTrigger, StartupTrigger (optional MaxRuntimeTicks caps runtime).")
	}
	entries, valErr := validateAndNormalizeTriggers(args.Triggers)
	if valErr != nil {
		return nil, jf.ErrResult("%s", valErr)
	}
	normalizedTriggers := make([]any, len(entries))
	for i, entry := range entries {
		normalizedTriggers[i] = entry.ToMap()
	}
	return normalizedTriggers, nil
}

func handleServerSetTaskTriggers(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.ServerManageInput, normalizedTriggers []any) *mcp.CallToolResult {
	task, errRes := resolveScheduledTask(ctx, client, args.TaskID)
	if errRes != nil {
		return errRes
	}
	id := jf.GetString(task, "Id")
	if id == "" {
		id = args.TaskID
	}
	name := jf.GetString(task, "Name")
	if name == "" {
		name = id
	}
	curTriggers := jf.ToSlice(task["Triggers"])
	var warning string
	if len(normalizedTriggers) == 0 {
		warning = fmt.Sprintf("Remove all scheduled triggers from task '%s'? It will only run when started manually.", name)
		if len(curTriggers) > 0 {
			warning += fmt.Sprintf(" Current schedule: %s.", formatTriggerSummary(curTriggers))
		}
	} else {
		warning = fmt.Sprintf("Replace scheduled triggers for task '%s' with: %s?", name, formatTriggerSummary(normalizedTriggers))
		if len(curTriggers) > 0 {
			warning += fmt.Sprintf(" Current schedule: %s.", formatTriggerSummary(curTriggers))
			if triggersHaveRuntimeCap(curTriggers) && !triggersHaveRuntimeCap(normalizedTriggers) {
				warning += " Warning: the new triggers omit MaxRuntimeTicks and remove the current max runtime cap."
			}
		}
	}
	if result := jf.DestructiveGate(ctx, req, args.Confirm, warning); result != nil {
		return result
	}
	endpoint := fmt.Sprintf("/ScheduledTasks/%s/Triggers", jf.SanitizeID(id))
	if err := client.PostNoContent(ctx, endpoint, nil, normalizedTriggers); err != nil {
		return apiErr("set triggers", err)
	}
	if len(normalizedTriggers) == 0 {
		return jf.TextResult(fmt.Sprintf("Task triggers updated for '%s': manual only (all scheduled triggers removed).", name))
	}
	return jf.TextResult(fmt.Sprintf("Task triggers updated for '%s': %s.", name, formatTriggerSummary(normalizedTriggers)))
}

func resolveScheduledTask(ctx context.Context, client jf.Client, rawTaskID string) (map[string]any, *mcp.CallToolResult) {
	trimmed := strings.TrimSpace(rawTaskID)
	if trimmed == "" {
		return nil, jf.ErrResult("task_id is required. Use 'list_tasks' to find scheduled task names, keys, or IDs.")
	}
	if !strings.ContainsAny(trimmed, " \t") {
		var direct map[string]any
		err := client.Get(ctx, "/ScheduledTasks/"+jf.SanitizeID(trimmed), nil, &direct)
		if err == nil && len(direct) > 0 {
			return direct, nil
		}
		if err != nil {
			var apiErr *jf.APIError
			if !errors.As(err, &apiErr) || (apiErr.StatusCode != http.StatusNotFound && apiErr.StatusCode != http.StatusBadRequest) {
				return nil, jf.ErrResult("Jellyfin API error: %v", err)
			}
		}
	}

	var tasks []map[string]any
	if err := client.Get(ctx, "/ScheduledTasks", nil, &tasks); err != nil {
		return nil, jf.ErrResult("Jellyfin API error: %v", err)
	}
	normQuery := jf.NormalizeID(trimmed)
	for _, t := range tasks {
		id := strings.TrimSpace(jf.GetString(t, "Id"))
		if id != "" && (strings.EqualFold(id, trimmed) || (normQuery != "" && jf.NormalizeID(id) == normQuery)) {
			return fetchFullTaskIfPossible(ctx, client, t), nil
		}
	}
	for _, t := range tasks {
		if key := strings.TrimSpace(jf.GetString(t, "Key")); key != "" && strings.EqualFold(key, trimmed) {
			return fetchFullTaskIfPossible(ctx, client, t), nil
		}
	}
	for _, t := range tasks {
		if name := strings.TrimSpace(jf.GetString(t, "Name")); name != "" && strings.EqualFold(name, trimmed) {
			return fetchFullTaskIfPossible(ctx, client, t), nil
		}
	}

	qLower := strings.ToLower(trimmed)
	var closeNames []string
	for _, t := range tasks {
		name := strings.TrimSpace(jf.GetString(t, "Name"))
		key := strings.TrimSpace(jf.GetString(t, "Key"))
		if (name != "" && strings.Contains(strings.ToLower(name), qLower)) || (key != "" && strings.Contains(strings.ToLower(key), qLower)) {
			if name != "" {
				closeNames = append(closeNames, fmt.Sprintf("'%s'", name))
			}
		}
	}
	hint := "Use 'list_tasks' to see scheduled task names, keys, and IDs."
	if len(closeNames) > 0 {
		if len(closeNames) > 5 {
			closeNames = closeNames[:5]
		}
		hint = fmt.Sprintf("Matching task names: %s. Pass the exact task name, key, or ID from 'list_tasks'.", strings.Join(closeNames, ", "))
	}
	return nil, jf.ErrResultWithHint(hint, "No scheduled task matches %q.", trimmed)
}

func fetchFullTaskIfPossible(ctx context.Context, client jf.Client, summary map[string]any) map[string]any {
	id := strings.TrimSpace(jf.GetString(summary, "Id"))
	if id == "" {
		return summary
	}
	var full map[string]any
	if err := client.Get(ctx, "/ScheduledTasks/"+jf.SanitizeID(id), nil, &full); err == nil && len(full) > 0 {
		return full
	}
	return summary
}

func formatScheduledTasksList(tasks []map[string]any) string {
	items := make([]map[string]any, 0, len(tasks))
	var runningCount, cancellingCount, idleCount int
	var completedCount, failedCount, neverRunCount, otherStatusCount int
	var scheduledCount, manualOnlyCount, hiddenCount int

	for _, t := range tasks {
		state := jf.GetString(t, "State")
		switch state {
		case "Running":
			runningCount++
		case "Cancelling":
			cancellingCount++
		default:
			idleCount++
		}
		isHidden := jf.GetBool(t, "IsHidden")
		if isHidden {
			hiddenCount++
		}
		triggers := jf.ToSlice(t["Triggers"])
		schedule := "manual only (no triggers)"
		if len(triggers) > 0 {
			scheduledCount++
			schedule = formatTriggerSummary(triggers)
		} else {
			manualOnlyCount++
		}

		row := map[string]any{
			"id":        jf.GetString(t, "Id"),
			"key":       jf.GetString(t, "Key"),
			"name":      jf.GetString(t, "Name"),
			"state":     state,
			"category":  jf.GetString(t, "Category"),
			"enabled":   len(triggers) > 0,
			"is_hidden": isHidden,
			"schedule":  schedule,
		}
		if pctRaw, hasPct := t["CurrentProgressPercentage"]; hasPct && pctRaw != nil {
			if pct, ok := toFloat64(pctRaw); ok {
				row["progress_pct"] = math.Round(pct*10) / 10
			}
		}
		if le := jf.ToMap(t["LastExecutionResult"]); le != nil {
			status := jf.GetString(le, "Status")
			row["last_status"] = status
			row["last_end"] = jf.LocalDateTime(jf.GetString(le, "EndTimeUtc"))
			if errMsg := strings.TrimSpace(jf.GetString(le, "ErrorMessage")); errMsg != "" {
				row["last_error"] = errMsg
			}
			switch status {
			case "Completed":
				completedCount++
			case "Failed", "Aborted":
				failedCount++
			default:
				otherStatusCount++
			}
		} else {
			neverRunCount++
			row["last_status"] = "never_run"
		}
		items = append(items, row)
	}

	var stateParts []string
	if runningCount > 0 {
		stateParts = append(stateParts, fmt.Sprintf("%d running", runningCount))
	}
	if cancellingCount > 0 {
		stateParts = append(stateParts, fmt.Sprintf("%d cancelling", cancellingCount))
	}
	stateParts = append(stateParts, fmt.Sprintf("%d idle", idleCount))

	lastRunSummary := fmt.Sprintf("last run: %d completed, %d failed, %d never run", completedCount, failedCount, neverRunCount)
	if otherStatusCount > 0 {
		lastRunSummary += fmt.Sprintf(", %d other", otherStatusCount)
	}
	return fmt.Sprintf("Scheduled tasks (%d total, unfiltered list because list_tasks cannot filter server-side: %s; %s; schedule: %d automatic with enabled=true, %d manual-only with enabled=false; %d hidden; Jellyfin cannot pause tasks: stop_task cancels only an active run and discards progress, and set_task_triggers replaces recurring schedules rather than pausing):\n\n%s",
		len(items), strings.Join(stateParts, ", "), lastRunSummary, scheduledCount, manualOnlyCount, hiddenCount, jf.FormatJSON(items))
}

func enrichTaskDetail(task map[string]any) map[string]any {
	localized := jf.ToMap(jf.LocalizeInstants(task, "StartTimeUtc", "EndTimeUtc"))
	if localized == nil {
		return task
	}
	out := make(map[string]any, len(localized)+2)
	for k, v := range localized {
		out[k] = v
	}
	out["control_note"] = "Jellyfin cannot pause tasks: stop_task cancels only a Running task (discarding progress), and set_task_triggers replaces recurring schedules rather than pausing."
	rawTriggers := jf.ToSlice(out["Triggers"])
	if len(rawTriggers) == 0 {
		out["schedule_summary"] = "manual only (no triggers)"
	} else {
		out["schedule_summary"] = formatTriggerSummary(rawTriggers)
		enrichedTriggers := make([]map[string]any, 0, len(rawTriggers))
		for _, rt := range rawTriggers {
			tm := jf.ToMap(rt)
			if tm == nil {
				continue
			}
			cp := make(map[string]any, len(tm)+2)
			for k, v := range tm {
				cp[k] = v
			}
			cp["readable"] = formatTriggerSummary([]any{tm})
			if maxTicks, ok := triggerFieldTicks(tm, "MaxRuntimeTicks"); ok && maxTicks > 0 {
				cp["max_runtime"] = formatIntervalTicks(maxTicks)
			}
			enrichedTriggers = append(enrichedTriggers, cp)
		}
		out["Triggers"] = enrichedTriggers
	}
	if le := jf.ToMap(out["LastExecutionResult"]); le != nil {
		leCopy := make(map[string]any, len(le))
		for k, v := range le {
			leCopy[k] = v
		}
		if longErr := strings.TrimSpace(jf.GetString(leCopy, "LongErrorMessage")); longErr != "" {
			leCopy["LongErrorMessage"] = firstTraceLine(longErr)
		}
		out["LastExecutionResult"] = leCopy
	}
	return out
}

func firstTraceLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			return jf.Truncate(trimmed, 300)
		}
	}
	return ""
}

func formatTaskJSON(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return jf.FormatJSON(v)
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

const ticksPerDay int64 = 24 * 3600 * jf.TicksPerSecond

var canonicalWeekdays = map[string]string{
	"sunday":    "Sunday",
	"monday":    "Monday",
	"tuesday":   "Tuesday",
	"wednesday": "Wednesday",
	"thursday":  "Thursday",
	"friday":    "Friday",
	"saturday":  "Saturday",
}

func validateAndNormalizeTriggers(raw []map[string]any) ([]jf.TaskTriggerEntry, error) {
	out := make([]jf.TaskTriggerEntry, 0, len(raw))
	for i, m := range raw {
		if m == nil {
			return nil, fmt.Errorf("triggers[%d] must be a JSON object", i)
		}
		var (
			rawType       any
			hasType       bool
			rawDay        any
			hasDay        bool
			rawTimeOfDay  any
			hasTimeOfDay  bool
			rawInterval   any
			hasInterval   bool
			rawMaxRuntime any
			hasMaxRuntime bool
		)
		for k, v := range m {
			switch strings.ToLower(strings.TrimSpace(k)) {
			case "type":
				rawType, hasType = v, true
			case "dayofweek":
				rawDay, hasDay = v, true
			case "timeofdayticks", "timeofday":
				if hasTimeOfDay {
					return nil, fmt.Errorf("triggers[%d] specifies TimeOfDayTicks more than once", i)
				}
				rawTimeOfDay, hasTimeOfDay = v, true
			case "intervalticks", "interval":
				if hasInterval {
					return nil, fmt.Errorf("triggers[%d] specifies IntervalTicks more than once", i)
				}
				rawInterval, hasInterval = v, true
			case "maxruntimeticks", "maxruntime":
				if hasMaxRuntime {
					return nil, fmt.Errorf("triggers[%d] specifies MaxRuntimeTicks more than once", i)
				}
				rawMaxRuntime, hasMaxRuntime = v, true
			case "readable", "max_runtime":
				// Ignore read-only enrichment fields if a caller echoes get_task output.
			default:
				return nil, fmt.Errorf("triggers[%d] has unknown field %q; valid TaskTriggerInfo fields are Type, TimeOfDayTicks (or '04:00'), IntervalTicks (or '12h'), DayOfWeek, and MaxRuntimeTicks (or '2h')", i, k)
			}
		}
		typeStr, ok := rawType.(string)
		if !hasType || !ok || strings.TrimSpace(typeStr) == "" {
			return nil, fmt.Errorf("triggers[%d].Type is required: use DailyTrigger, WeeklyTrigger, IntervalTrigger, or StartupTrigger", i)
		}
		var canonType string
		switch strings.ToLower(strings.TrimSpace(typeStr)) {
		case "dailytrigger", "daily":
			canonType = "DailyTrigger"
		case "weeklytrigger", "weekly":
			canonType = "WeeklyTrigger"
		case "intervaltrigger", "interval":
			canonType = "IntervalTrigger"
		case "startuptrigger", "startup":
			canonType = "StartupTrigger"
		default:
			return nil, fmt.Errorf("triggers[%d].Type %q is invalid: valid types are DailyTrigger, WeeklyTrigger, IntervalTrigger, and StartupTrigger", i, typeStr)
		}

		entry := jf.TaskTriggerEntry{Type: canonType}
		switch canonType {
		case "DailyTrigger":
			if !hasTimeOfDay {
				return nil, fmt.Errorf("triggers[%d] (DailyTrigger) requires TimeOfDayTicks (0..863999999999 ticks or 'HH:MM' such as '03:00')", i)
			}
			if hasInterval || hasDay {
				return nil, fmt.Errorf("triggers[%d] (DailyTrigger) does not accept IntervalTicks or DayOfWeek", i)
			}
			tod, err := parseTimeOfDayValue(rawTimeOfDay)
			if err != nil {
				return nil, fmt.Errorf("triggers[%d].TimeOfDayTicks: %w", i, err)
			}
			entry.TimeOfDayTicks = &tod

		case "WeeklyTrigger":
			if !hasDay {
				return nil, fmt.Errorf("triggers[%d] (WeeklyTrigger) requires DayOfWeek (Sunday, Monday, Tuesday, Wednesday, Thursday, Friday, or Saturday)", i)
			}
			if !hasTimeOfDay {
				return nil, fmt.Errorf("triggers[%d] (WeeklyTrigger) requires TimeOfDayTicks (0..863999999999 ticks or 'HH:MM' such as '03:00')", i)
			}
			if hasInterval {
				return nil, fmt.Errorf("triggers[%d] (WeeklyTrigger) does not accept IntervalTicks", i)
			}
			dayStr, ok := rawDay.(string)
			canonDay := canonicalWeekdays[strings.ToLower(strings.TrimSpace(dayStr))]
			if !ok || canonDay == "" {
				return nil, fmt.Errorf("triggers[%d].DayOfWeek %v is invalid: use Sunday, Monday, Tuesday, Wednesday, Thursday, Friday, or Saturday", i, rawDay)
			}
			tod, err := parseTimeOfDayValue(rawTimeOfDay)
			if err != nil {
				return nil, fmt.Errorf("triggers[%d].TimeOfDayTicks: %w", i, err)
			}
			entry.DayOfWeek = canonDay
			entry.TimeOfDayTicks = &tod

		case "IntervalTrigger":
			if !hasInterval {
				return nil, fmt.Errorf("triggers[%d] (IntervalTrigger) requires IntervalTicks (> 0 ticks or duration such as '12h' or '30m')", i)
			}
			if hasTimeOfDay || hasDay {
				return nil, fmt.Errorf("triggers[%d] (IntervalTrigger) does not accept TimeOfDayTicks or DayOfWeek", i)
			}
			iv, err := parseDurationTicksValue(rawInterval, "IntervalTicks")
			if err != nil {
				return nil, fmt.Errorf("triggers[%d].IntervalTicks: %w", i, err)
			}
			entry.IntervalTicks = &iv

		case "StartupTrigger":
			if hasTimeOfDay || hasInterval || hasDay {
				return nil, fmt.Errorf("triggers[%d] (StartupTrigger) does not accept TimeOfDayTicks, IntervalTicks, or DayOfWeek", i)
			}
		}

		if hasMaxRuntime && rawMaxRuntime != nil {
			maxTicks, err := parseDurationTicksValue(rawMaxRuntime, "MaxRuntimeTicks")
			if err != nil {
				return nil, fmt.Errorf("triggers[%d].MaxRuntimeTicks: %w", i, err)
			}
			entry.MaxRuntimeTicks = &maxTicks
		}
		out = append(out, entry)
	}
	return out, nil
}

func parseTimeOfDayValue(v any) (int64, error) {
	if s, ok := v.(string); ok {
		trimmed := strings.TrimSpace(s)
		if parts := strings.Split(trimmed, ":"); len(parts) == 2 || len(parts) == 3 {
			hh, errH := strconv.Atoi(parts[0])
			mm, errM := strconv.Atoi(parts[1])
			ss := 0
			var errS error
			if len(parts) == 3 {
				ss, errS = strconv.Atoi(parts[2])
			}
			if errH == nil && errM == nil && errS == nil && hh >= 0 && hh < 24 && mm >= 0 && mm < 60 && ss >= 0 && ss < 60 {
				return int64(hh*3600+mm*60+ss) * jf.TicksPerSecond, nil
			}
		}
		return 0, fmt.Errorf("expected integer ticks in 0..863999999999 or 24-hour 'HH:MM' (such as '04:00'), got %q", s)
	}
	ticks, ok := strictInt64(v)
	if !ok {
		return 0, fmt.Errorf("expected integer ticks in 0..863999999999 or 'HH:MM', got %v", v)
	}
	if ticks < 0 || ticks >= ticksPerDay {
		return 0, fmt.Errorf("must be between 0 (00:00) and 863999999999 (under 24 hours), got %d", ticks)
	}
	return ticks, nil
}

func parseDurationTicksValue(v any, field string) (int64, error) {
	if s, ok := v.(string); ok {
		trimmed := strings.TrimSpace(s)
		if d, err := time.ParseDuration(trimmed); err == nil && d > 0 {
			return int64(d / (100 * time.Nanosecond)), nil
		}
		if n, err := strconv.ParseInt(trimmed, 10, 64); err == nil && n > 0 {
			return n, nil
		}
		return 0, fmt.Errorf("expected positive ticks or duration string (such as '2h' or '30m') for %s, got %q", field, s)
	}
	ticks, ok := strictInt64(v)
	if !ok || ticks <= 0 {
		return 0, fmt.Errorf("expected a positive integer tick count (> 0; 1 hour is 36000000000 ticks) or duration string (such as '2h'), got %v", v)
	}
	return ticks, nil
}

func triggersHaveRuntimeCap(triggers []any) bool {
	for _, raw := range triggers {
		if m := jf.ToMap(raw); m != nil {
			if ticks, ok := triggerFieldTicks(m, "MaxRuntimeTicks"); ok && ticks > 0 {
				return true
			}
		}
	}
	return false
}

func formatTriggerSummary(triggers []any) string {
	parts := make([]string, 0, len(triggers))
	for _, raw := range triggers {
		m := jf.ToMap(raw)
		if m == nil {
			parts = append(parts, "custom trigger")
			continue
		}
		trigType := triggerFieldString(m, "Type")
		var desc string
		switch trigType {
		case "DailyTrigger":
			if ticks, ok := triggerFieldTicks(m, "TimeOfDayTicks"); ok {
				desc = "daily at " + formatTimeOfDayTicks(ticks)
			} else {
				desc = "daily"
			}
		case "WeeklyTrigger":
			day := triggerFieldString(m, "DayOfWeek")
			if ticks, ok := triggerFieldTicks(m, "TimeOfDayTicks"); ok {
				if day != "" {
					desc = fmt.Sprintf("weekly on %s at %s", day, formatTimeOfDayTicks(ticks))
				} else {
					desc = "weekly at " + formatTimeOfDayTicks(ticks)
				}
			} else if day != "" {
				desc = "weekly on " + day
			} else {
				desc = "weekly"
			}
		case "IntervalTrigger":
			if ticks, ok := triggerFieldTicks(m, "IntervalTicks"); ok && ticks > 0 {
				desc = "every " + formatIntervalTicks(ticks)
			} else {
				desc = "on an interval"
			}
		case "StartupTrigger":
			desc = "at server startup"
		default:
			if trigType != "" {
				desc = trigType
			} else {
				desc = "custom trigger"
			}
		}
		if maxTicks, ok := triggerFieldTicks(m, "MaxRuntimeTicks"); ok && maxTicks > 0 {
			desc += " (max runtime " + formatIntervalTicks(maxTicks) + ")"
		}
		parts = append(parts, desc)
	}
	return strings.Join(parts, ", ")
}

func triggerFieldTicks(m map[string]any, key string) (int64, bool) {
	for k, v := range m {
		if !strings.EqualFold(k, key) {
			continue
		}
		switch n := v.(type) {
		case float64:
			return int64(n), true
		case int64:
			return n, true
		case int:
			return int64(n), true
		}
	}
	return 0, false
}

func formatTimeOfDayTicks(ticks int64) string {
	totalMinutes := (ticks / jf.TicksPerSecond) / 60
	hours := (totalMinutes / 60) % 24
	minutes := totalMinutes % 60
	return fmt.Sprintf("%02d:%02d", hours, minutes)
}

func formatIntervalTicks(ticks int64) string {
	seconds := ticks / jf.TicksPerSecond
	if seconds >= 3600 && seconds%3600 == 0 {
		hours := seconds / 3600
		if hours == 1 {
			return "1 hour"
		}
		return fmt.Sprintf("%d hours", hours)
	}
	if seconds >= 60 && seconds%60 == 0 {
		mins := seconds / 60
		if mins == 1 {
			return "1 minute"
		}
		return fmt.Sprintf("%d minutes", mins)
	}
	if seconds == 1 {
		return "1 second"
	}
	return fmt.Sprintf("%d seconds", seconds)
}
