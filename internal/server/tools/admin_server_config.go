package tools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

const serverSection404Hint = "Valid named sections include encoding (transcoding), network, branding, metadata, livetv, xbmcmetadata, and database (or pass key='root' for general server settings shown by get_config); use list_tasks/get_task/set_task_triggers for scheduled jobs and runtime limits (such as trickplay or library scans), jellyfin_users for user settings, jellyfin_plugins for plugin settings, and jellyfin_library_manage for library options."

func registerServerManageTool(server *mcp.Server, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool) {
	ok, ro, annot := toolMode(enabled, "jellyfin_server", AnnotDestructive, AnnotReadOnly)
	if !ok {
		return
	}
	srvActions := MultiActionCatalogs["jellyfin_server"]
	schema := jf.WithEnums[jf.ServerManageInput](map[string][]any{
		"action": srvActions.AllEnum(),
	})
	desc := "Manage root and named server config sections, backups, scheduled tasks, and power. " +
		"Ungated writes (not refused by --disable-destructive; get user agreement first): create_backup, start_task. " +
		"--disable-destructive refuses update_config_section, restore_backup, stop_task, set_task_triggers, restart, and shutdown. " +
		"Backups: create_backup runs a synchronous full backup of database, metadata, subtitles, and trickplay (selective partial backups are Dashboard -> Backups only); backups never include media files and have no scheduling, deletion, download, or partial restore. " +
		"Config and tasks: get_config reads root ServerConfiguration only (separate from the 7 named sections encoding, network, branding, metadata, livetv, xbmcmetadata, and database; read get_config plus all 7 named sections with get_config_section to export all settings, as no file is saved to disk); update_config_section writes either key='root' (alias 'general') or one named section per call. Schedules and runtime caps (trickplay, scans) live on tasks (set_task_triggers MaxRuntimeTicks), not config; stop_task cancels the current run only (progress lost, schedule kept). " +
		"Unsupported (state the tool gap, never blame --disable-destructive or call a stand-in): resetting defaults, creating/pausing tasks, scheduling config/restarts, upgrading Jellyfin, rebooting the host, or starting an offline server."
	if ro {
		schema = jf.WithEnumsFiltered[jf.ServerManageInput](map[string][]any{"action": srvActions.ReadOnlyEnum()}, []string{"action", "key", "file_name", "task_id"})
		desc = "Read root server configuration with summary (excludes the 7 named sections; call get_config_section with key for encoding, network, branding, metadata, livetv, xbmcmetadata, or database, and read get_config plus all 7 sections for a complete export), inspect sorted backups and archive manifests (call backup_manifest with file_name; backups cover database, metadata, subtitles, and trickplay, never media files), and view scheduled tasks and their trigger schedules. Config updates, backup creation/restore, task control, and server power actions require the admin-server toolset."
	}
	mcp.AddTool(server, &mcp.Tool{
		Name:        "jellyfin_server",
		Title:       "Server Management",
		InputSchema: schema,
		Description: desc,
		Annotations: annot,
	}, func(ctx context.Context, req *mcp.CallToolRequest, args jf.ServerManageInput) (*mcp.CallToolResult, any, error) {
		if ro {
			if res := srvActions.RequireReadOnly(args.Action); res != nil {
				return res, nil, nil
			}
		}
		if res := rejectStrayServerParams(args); res != nil {
			return res, nil, nil
		}
		switch args.Action {
		case "get_config":
			return readRootConfigResult(ctx, client), nil, nil

		case "get_config_section":
			return handleServerGetConfigSection(ctx, client, args), nil, nil

		case "update_config_section":
			key, isRoot, errRes := prepareServerUpdateConfigSection(args)
			if errRes != nil {
				return errRes, nil, nil
			}
			if res := jf.DestructiveDisabledError(ctx); res != nil {
				return res, nil, nil
			}
			return handleServerUpdateConfigSection(ctx, req, client, args, key, isRoot), nil, nil

		case "list_backups":
			return handleServerListBackups(ctx, client), nil, nil

		case "backup_manifest":
			return handleServerBackupManifest(ctx, client, args), nil, nil

		case "create_backup":
			return handleServerCreateBackup(ctx, client), nil, nil

		case "restore_backup":
			args.FileName = strings.TrimSpace(args.FileName)
			if args.FileName == "" {
				return jf.ErrResult("file_name is required for restore_backup: the backup's file name, or the Path list_backups shows for it. Use 'backup_manifest' to check what it contains first."), nil, nil
			}
			if res := jf.DestructiveDisabledError(ctx); res != nil {
				return res, nil, nil
			}
			return handleServerRestoreBackup(ctx, req, client, args), nil, nil

		case "list_tasks":
			return handleServerListTasks(ctx, client), nil, nil

		case "get_task":
			return handleServerGetTask(ctx, client, args), nil, nil

		case "start_task":
			return handleServerStartTask(ctx, client, args), nil, nil

		case "stop_task":
			args.TaskID = strings.TrimSpace(args.TaskID)
			if args.TaskID == "" {
				return jf.ErrResult("task_id is required for stop_task (pass a task ID, Key, or Name from 'list_tasks')."), nil, nil
			}
			if res := jf.DestructiveDisabledError(ctx); res != nil {
				return res, nil, nil
			}
			return handleServerStopTask(ctx, req, client, args), nil, nil

		case "set_task_triggers":
			normalizedTriggers, errRes := prepareServerTaskTriggers(&args)
			if errRes != nil {
				return errRes, nil, nil
			}
			if res := jf.DestructiveDisabledError(ctx); res != nil {
				return res, nil, nil
			}
			return handleServerSetTaskTriggers(ctx, req, client, args, normalizedTriggers), nil, nil

		case "restart":
			if res := jf.DestructiveDisabledError(ctx); res != nil {
				return res, nil, nil
			}
			return handleServerRestart(ctx, req, client, args), nil, nil

		case "shutdown":
			if res := jf.DestructiveDisabledError(ctx); res != nil {
				return res, nil, nil
			}
			return handleServerShutdown(ctx, req, client, args), nil, nil

		default:
			return srvActions.InvalidActionErr(args.Action), nil, nil
		}
	})
}

func handleServerGetConfigSection(ctx context.Context, client jf.Client, args jf.ServerManageInput) *mcp.CallToolResult {
	args.Key = canonicalConfigSectionKey(args.Key)
	if args.Key == "" {
		return jf.ErrResult("key is required for get_config_section. Valid keys: 'root' (alias 'general'), encoding (alias transcoding), network, branding, metadata, livetv, xbmcmetadata, database.")
	}
	if args.Key == "root" {
		return readRootConfigResult(ctx, client)
	}
	config, errRes := getConfigSectionAny(ctx, client, args.Key)
	if errRes != nil {
		return errRes
	}
	if strings.EqualFold(args.Key, "livetv") {
		redactLiveTVConfig(config)
	}
	jf.RedactSecrets(config)
	if strings.EqualFold(args.Key, "network") {
		return jf.TextResult(fmt.Sprintf("Config section '%s' (configured settings only; state up front that external network reachability cannot be tested from here and do not answer Yes or No from settings alone; EnableRemoteAccess controls non-local IPs, when EnableHttps is false Jellyfin listens only on InternalHttpPort so PublicHttpsPort is inactive, and behind KnownProxies/PublishedServerUriBySubnet external clients use the reverse proxy's published scheme and port):\n\n%s", args.Key, jf.FormatJSON(config)))
	}
	var notes []string
	if strings.EqualFold(args.Key, "encoding") {
		if summary := formatEncodingSectionSummary(config); summary != "" {
			notes = append(notes, summary)
		}
	}
	if unset := jf.UnsetServerSectionFields(args.Key, config); len(unset) > 0 {
		notes = append(notes, "unset nullable fields omitted by Jellyfin: "+strings.Join(unset, ", "))
	}
	if len(notes) > 0 {
		return jf.TextResult(fmt.Sprintf("Config section '%s':\n(%s)\n\n%s", args.Key, strings.Join(notes, "; "), jf.FormatJSON(config)))
	}
	return jf.TextResult(fmt.Sprintf("Config section '%s':\n\n%s", args.Key, jf.FormatJSON(config)))
}

func prepareServerUpdateConfigSection(args jf.ServerManageInput) (string, bool, *mcp.CallToolResult) {
	key := canonicalConfigSectionKey(args.Key)
	if key == "" {
		if patchMap, ok := jf.AsConfigMap(args.Config); ok && len(patchMap) > 0 {
			inferred, rootFields := jf.ClassifyServerPatchFields(patchMap)
			switch {
			case inferred != "" && len(rootFields) == 0:
				if _, vErr := jf.ValidateServerSectionPatch(inferred, nil, patchMap); vErr == nil {
					key = inferred
				}
			case len(rootFields) > 0 && inferred == "":
				if _, vErr := jf.ValidateServerRootPatch(nil, patchMap); vErr == nil {
					key = "root"
				}
			}
		}
	}
	if key == "" {
		return "", false, missingUpdateSectionKeyErr(args.Config)
	}
	isRoot := key == "root"
	if !isRoot && !jf.IsKnownServerSectionKey(key) {
		if sug := jf.SuggestServerSectionKey(key); sug != "" {
			return "", false, jf.ErrResultWithHint(serverSection404Hint, "Unknown config section %q (did you mean %q?).", key, sug)
		}
	}
	if args.Config == nil {
		return "", false, jf.ErrResult("config is required for update_config_section: provide a JSON object of PascalCase fields to update in '%s'.", key)
	}
	if containsRedaction(args.Config) {
		if strings.EqualFold(key, "livetv") {
			return "", false, jf.ErrResult("Nothing was changed: the config carries redacted values from get_config_section (tuner URLs and listing-provider credentials are shown redacted), and writing it would replace the real ones. Edit the Live TV settings in the Jellyfin dashboard instead.")
		}
		return "", false, jf.ErrResult("Nothing was changed: the config carries a redacted value from get_config_section (secrets are shown as \"%s\"), and writing it would replace the real one. Send only the fields to change; fields left out of config keep their values.", jf.RedactedValue)
	}
	if prePatch, ok := jf.AsConfigMap(args.Config); ok && len(prePatch) > 0 {
		if isRoot {
			if _, err := jf.ValidateServerRootPatch(nil, prePatch); err != nil {
				return "", false, jf.ErrResult("%s", err)
			}
		} else if jf.IsKnownServerSectionKey(key) {
			if _, err := jf.ValidateServerSectionPatch(key, nil, prePatch); err != nil {
				return "", false, jf.ErrResult("%s", err)
			}
		}
	}
	return key, isRoot, nil
}

func handleServerUpdateConfigSection(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.ServerManageInput, key string, isRoot bool) *mcp.CallToolResult {
	patch, ok := jf.AsConfigMap(args.Config)
	if !ok || len(patch) == 0 {
		return jf.ErrResult("config must be a non-empty JSON object of configuration fields for '%s'.", key)
	}
	var current map[string]any
	var errRes *mcp.CallToolResult
	if isRoot {
		if err := client.Get(ctx, "/System/Configuration", nil, &current); err != nil {
			return apiErr("read server configuration", err)
		}
	} else {
		current, errRes = getConfigSectionMap(ctx, client, key)
		if errRes != nil {
			return errRes
		}
	}
	if current != nil && len(current) == 0 {
		return jf.ErrResult("Refusing to update '%s' configuration: Jellyfin returned an empty configuration object, so merging a partial patch would overwrite unpopulated fields.", key)
	}
	var err error
	if isRoot {
		patch, err = jf.ValidateServerRootPatch(current, patch)
	} else {
		patch, err = jf.ValidateServerSectionPatch(key, current, patch)
	}
	if err != nil {
		return jf.ErrResult("%s", err)
	}
	if pathErr := validateServerPatchDirectoryPaths(ctx, client, patch); pathErr != nil {
		return pathErr
	}
	merged := jf.MergeConfig(current, patch)
	changes := jf.DiffConfig(current, merged)
	if len(current) > 0 && len(changes) == 0 {
		if isRoot {
			return jf.TextResult("Server root configuration already has those values; nothing changed.")
		}
		return jf.TextResult(fmt.Sprintf("Config section '%s' already has those values; nothing changed.", key))
	}
	var warning string
	if isRoot {
		if len(current) > 0 {
			warning = fmt.Sprintf("Update server root configuration (general settings)? Changes: %s. Other root settings stay unchanged.", jf.FormatConfigChanges(changes))
		} else {
			warning = fmt.Sprintf("Update server root configuration (general settings)? Settings: %s.", jf.FormatConfigChanges(changes))
		}
	} else if len(current) > 0 {
		warning = fmt.Sprintf("Update server '%s' configuration section? Changes: %s. Other settings in '%s' stay unchanged.", key, jf.FormatConfigChanges(changes), key)
	} else {
		warning = fmt.Sprintf("Update server '%s' configuration section? Settings: %s.", key, jf.FormatConfigChanges(changes))
	}
	inactiveNote := encodingInactiveDependencyNote(key, changes, merged)
	if strings.EqualFold(key, "network") {
		warning += " Warning: changing ports, HTTPS, BaseUrl, EnableRemoteAccess, or RemoteIPFilter can lock out remote or HTTP clients (including this MCP connection) and requires a Jellyfin restart to bind new listener settings."
	}
	warning += inactiveNote
	if result := jf.DestructiveGate(ctx, req, args.Confirm, warning); result != nil {
		return result
	}
	endpoint := "/System/Configuration"
	if !isRoot {
		endpoint = fmt.Sprintf("/System/Configuration/%s", jf.SanitizeID(key))
	}
	if err := client.PostNoContent(ctx, endpoint, nil, merged); err != nil {
		return apiErr("update config section", err)
	}
	restartNote := ""
	var sysInfo map[string]any
	if err := client.Get(ctx, "/System/Info", nil, &sysInfo); err == nil && sysInfo != nil {
		if _, hasFlag := sysInfo["HasPendingRestart"]; hasFlag {
			if jf.GetBool(sysInfo, "HasPendingRestart") {
				restartNote = " A server restart is needed for pending changes to take effect."
			} else {
				restartNote = " No server restart is needed."
			}
		}
	}
	if isRoot {
		return jf.TextResult(fmt.Sprintf("Server root configuration updated (%s).%s", jf.FormatConfigChanges(changes), restartNote))
	}
	return jf.TextResult(fmt.Sprintf("Config section '%s' updated (%s).%s%s", key, jf.FormatConfigChanges(changes), restartNote, inactiveNote))
}

func handleServerRestart(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.ServerManageInput) *mcp.CallToolResult {
	warning := "Restart the Jellyfin server? It is unavailable while it restarts, and playback stops." + activeSessionNote(ctx, client)
	if result := jf.DestructiveGate(ctx, req, args.Confirm, warning); result != nil {
		return result
	}
	if err := client.PostNoContent(ctx, "/System/Restart", nil, nil); err != nil {
		return apiErr("restart server", err)
	}
	return jf.TextResult("Server restart started. The server is unavailable until it comes back.")
}

func handleServerShutdown(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.ServerManageInput) *mcp.CallToolResult {
	warning := "Shut down the Jellyfin server? It stays off until someone starts it again by hand." + activeSessionNote(ctx, client)
	if result := jf.DestructiveGate(ctx, req, args.Confirm, warning); result != nil {
		return result
	}
	if err := client.PostNoContent(ctx, "/System/Shutdown", nil, nil); err != nil {
		return apiErr("shut down server", err)
	}
	return jf.TextResult("Server shutdown started. It stays off until someone starts it again by hand.")
}

func rejectStrayServerParams(args jf.ServerManageInput) *mcp.CallToolResult {
	hasKey := strings.TrimSpace(args.Key) != ""
	hasConfig := args.Config != nil
	hasFile := strings.TrimSpace(args.FileName) != ""
	hasTask := strings.TrimSpace(args.TaskID) != ""
	hasTriggers := args.Triggers != nil

	var stray []string
	switch args.Action {
	case "get_config", "list_backups", "create_backup", "list_tasks", "restart", "shutdown":
		if hasKey {
			stray = append(stray, "key")
		}
		if hasConfig {
			stray = append(stray, "config")
		}
		if hasFile {
			stray = append(stray, "file_name")
		}
		if hasTask {
			stray = append(stray, "task_id")
		}
		if hasTriggers {
			stray = append(stray, "triggers")
		}
	case "get_config_section":
		if hasConfig {
			stray = append(stray, "config (use action='update_config_section' to edit a section)")
		}
		if hasFile {
			stray = append(stray, "file_name")
		}
		if hasTask {
			stray = append(stray, "task_id")
		}
		if hasTriggers {
			stray = append(stray, "triggers")
		}
	case "update_config_section":
		if hasFile {
			stray = append(stray, "file_name")
		}
		if hasTask {
			stray = append(stray, "task_id")
		}
		if hasTriggers {
			stray = append(stray, "triggers")
		}
	case "backup_manifest", "restore_backup":
		if hasKey {
			stray = append(stray, "key")
		}
		if hasConfig {
			stray = append(stray, "config")
		}
		if hasTask {
			stray = append(stray, "task_id")
		}
		if hasTriggers {
			stray = append(stray, "triggers")
		}
	case "get_task", "start_task", "stop_task":
		if hasKey {
			stray = append(stray, "key")
		}
		if hasConfig {
			stray = append(stray, "config")
		}
		if hasFile {
			stray = append(stray, "file_name")
		}
		if hasTriggers {
			stray = append(stray, "triggers (use action='set_task_triggers' to replace a task schedule)")
		}
	case "set_task_triggers":
		if hasKey {
			stray = append(stray, "key")
		}
		if hasConfig {
			stray = append(stray, "config")
		}
		if hasFile {
			stray = append(stray, "file_name")
		}
	default:
		return nil
	}
	if len(stray) > 0 {
		return jf.ErrResult("Parameter(s) %s do not apply to action '%s'; omit them.", strings.Join(stray, ", "), args.Action)
	}
	return nil
}

func getConfigSectionAny(ctx context.Context, client jf.Client, key string) (any, *mcp.CallToolResult) {
	var config any
	endpoint := fmt.Sprintf("/System/Configuration/%s", jf.SanitizeID(key))
	if err := client.Get(ctx, endpoint, nil, &config); err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
			if sug := jf.SuggestServerSectionKey(key); sug != "" {
				return nil, jf.ErrResultWithHint(serverSection404Hint, "Unknown config section %q (did you mean %q?): %v", key, sug, err)
			}
			return nil, jf.ErrResultWithHint(serverSection404Hint, "Unknown config section %q: %v", key, err)
		}
		return nil, jf.ErrResult("Jellyfin API error: %v", err)
	}
	return config, nil
}

func getConfigSectionMap(ctx context.Context, client jf.Client, key string) (map[string]any, *mcp.CallToolResult) {
	var current map[string]any
	endpoint := fmt.Sprintf("/System/Configuration/%s", jf.SanitizeID(key))
	if err := client.Get(ctx, endpoint, nil, &current); err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
			if sug := jf.SuggestServerSectionKey(key); sug != "" {
				return nil, jf.ErrResultWithHint(serverSection404Hint, "Unknown config section %q (did you mean %q?): %v", key, sug, err)
			}
			return nil, jf.ErrResultWithHint(serverSection404Hint, "Unknown config section %q: %v", key, err)
		}
		return nil, jf.ErrResult("Jellyfin API error: %v", err)
	}
	return current, nil
}

func readRootConfigResult(ctx context.Context, client jf.Client) *mcp.CallToolResult {
	var config map[string]any
	if err := client.Get(ctx, "/System/Configuration", nil, &config); err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err)
	}
	jf.RedactSecrets(config)
	summary := formatRootConfigSummary(config)
	if summary != "" {
		return jf.TextResult(fmt.Sprintf("Server root configuration (root settings only, writable with update_config_section key='root'; excludes the 7 named sections encoding, network, branding, metadata, livetv, xbmcmetadata, and database — call get_config_section for each of the 7 sections too when exporting all settings, as no file is written to disk, and task schedules or runtime limits live on scheduled tasks):\n(%s)\n\n%s", summary, jf.FormatJSON(config)))
	}
	return jf.TextResult(fmt.Sprintf("Server root configuration (root settings only, writable with update_config_section key='root'; excludes the 7 named sections encoding, network, branding, metadata, livetv, xbmcmetadata, and database — call get_config_section for each of the 7 sections too when exporting all settings, as no file is written to disk, and task schedules or runtime limits live on scheduled tasks):\n\n%s", jf.FormatJSON(config)))
}

func formatRootConfigSummary(m map[string]any) string {
	if len(m) == 0 {
		return ""
	}
	var parts []string
	if name, ok := m["ServerName"]; ok && name != nil {
		parts = append(parts, fmt.Sprintf("ServerName=%q", jf.GetString(m, "ServerName")))
	}
	if ui := strings.TrimSpace(jf.GetString(m, "UICulture")); ui != "" {
		parts = append(parts, fmt.Sprintf("UICulture=%q", ui))
	}
	if _, ok := m["QuickConnectAvailable"]; ok && m["QuickConnectAvailable"] != nil {
		parts = append(parts, fmt.Sprintf("QuickConnectAvailable=%t", jf.GetBool(m, "QuickConnectAvailable")))
	}
	if _, ok := m["RemoteClientBitrateLimit"]; ok && m["RemoteClientBitrateLimit"] != nil {
		parts = append(parts, fmt.Sprintf("RemoteClientBitrateLimit=%d", jf.GetInt(m, "RemoteClientBitrateLimit")))
	}
	if _, ok := m["LogFileRetentionDays"]; ok && m["LogFileRetentionDays"] != nil {
		parts = append(parts, fmt.Sprintf("LogFileRetentionDays=%d", jf.GetInt(m, "LogFileRetentionDays")))
	}
	if _, ok := m["ActivityLogRetentionDays"]; ok && m["ActivityLogRetentionDays"] != nil {
		parts = append(parts, fmt.Sprintf("ActivityLogRetentionDays=%d", jf.GetInt(m, "ActivityLogRetentionDays")))
	}
	if _, okMin := m["MinResumePct"]; okMin && m["MinResumePct"] != nil {
		parts = append(parts, fmt.Sprintf("ResumePct=%d%%-%d%%", jf.GetInt(m, "MinResumePct"), jf.GetInt(m, "MaxResumePct")))
	}
	if _, ok := m["EnableMetrics"]; ok && m["EnableMetrics"] != nil {
		parts = append(parts, fmt.Sprintf("EnableMetrics=%t", jf.GetBool(m, "EnableMetrics")))
	}
	if len(parts) == 0 {
		return ""
	}
	return "summary: " + strings.Join(parts, ", ")
}

var serverDirectoryPathKeys = map[string]bool{
	"transcodingtemppath": true,
	"fallbackfontpath":    true,
	"recordingpath":       true,
	"movierecordingpath":  true,
	"seriesrecordingpath": true,
	"cachepath":           true,
	"metadatapath":        true,
}

func validateServerPatchDirectoryPaths(ctx context.Context, client jf.Client, patch map[string]any) *mcp.CallToolResult {
	keys := make([]string, 0, len(patch))
	for k := range patch {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !serverDirectoryPathKeys[strings.ToLower(k)] {
			continue
		}
		rawVal, ok := patch[k].(string)
		if !ok {
			continue
		}
		trimmed := strings.TrimSpace(rawVal)
		if trimmed == "" {
			continue
		}
		var entries []map[string]any
		err := client.Get(ctx, "/Environment/DirectoryContents", url.Values{"path": {trimmed}}, &entries)
		if err == nil {
			continue
		}
		var jfErr *jf.APIError
		if errors.As(err, &jfErr) {
			if jfErr.StatusCode == http.StatusNotFound || jfErr.StatusCode == http.StatusBadRequest {
				return jf.ErrResult("Directory path %q for '%s' does not exist or is not a directory on the Jellyfin server (%v). Use jellyfin_library_manage browse_drives or browse_directory to verify server paths before updating.", trimmed, k, err)
			}
			if jfErr.StatusCode == http.StatusForbidden {
				return jf.ErrResult("Jellyfin does not have permission to read directory path %q for '%s' (%v).", trimmed, k, err)
			}
		}
		return apiErr(fmt.Sprintf("verify directory path %q for '%s'", trimmed, k), err)
	}
	return nil
}

func missingUpdateSectionKeyErr(rawConfig any) *mcp.CallToolResult {
	patch, _ := jf.AsConfigMap(rawConfig)
	sec, rootFields := jf.ClassifyServerPatchFields(patch)
	switch {
	case len(rootFields) > 0 && sec != "":
		return jf.ErrResult("Patch mixes root ServerConfiguration fields (%s) with '%s' section fields. Update one target per call: pass key='root' for the root fields (%s), and pass key='%s' in a separate call for the '%s' fields.", strings.Join(rootFields, ", "), sec, strings.Join(rootFields, ", "), sec, sec)
	case len(rootFields) > 0:
		if _, err := jf.ValidateServerRootPatch(nil, patch); err != nil {
			return jf.ErrResult("%s", err)
		}
		return jf.ErrResult("key is required for update_config_section: pass key='root' (alias 'general') for root ServerConfiguration fields (%s), or one of the 7 named sections: encoding (alias transcoding), network, branding, metadata, livetv, xbmcmetadata, database.", strings.Join(rootFields, ", "))
	case sec != "":
		if _, err := jf.ValidateServerSectionPatch(sec, nil, patch); err != nil {
			return jf.ErrResult("%s", err)
		}
		return jf.ErrResult("key is required for update_config_section: those fields belong to section '%s', so pass key='%s' along with config. Valid keys: 'root' (alias 'general'), encoding (alias transcoding), network, branding, metadata, livetv, xbmcmetadata, database.", sec, sec)
	default:
		return jf.ErrResult("key is required for update_config_section. Valid keys: 'root' (alias 'general'), encoding (alias transcoding), network, branding, metadata, livetv, xbmcmetadata, database.")
	}
}

func formatEncodingSectionSummary(raw any) string {
	m := jf.ToMap(raw)
	if len(m) == 0 {
		return ""
	}
	hwType := strings.TrimSpace(jf.GetString(m, "HardwareAccelerationType"))
	if hwType == "" {
		hwType = "none"
	}
	hwEnc := jf.GetBool(m, "EnableHardwareEncoding")
	var parts []string
	if strings.EqualFold(hwType, "none") {
		parts = append(parts, "summary: hardware acceleration is OFF (HardwareAccelerationType=\"none\"; valid backends are amf, qsv, nvenc, vaapi, rkmpp, videotoolbox, v4l2m2m)")
	} else {
		parts = append(parts, fmt.Sprintf("summary: hardware acceleration=%s, hardware_encoding=%t", hwType, hwEnc))
		if strings.EqualFold(hwType, "qsv") {
			if dev := strings.TrimSpace(jf.GetString(m, "QsvDevice")); dev != "" {
				parts = append(parts, "active_device="+dev+" (QsvDevice; other backend fields such as VaapiDevice and EnableEnhancedNvdecDecoder are unused)")
			}
		} else if strings.EqualFold(hwType, "vaapi") {
			if dev := strings.TrimSpace(jf.GetString(m, "VaapiDevice")); dev != "" {
				parts = append(parts, "active_device="+dev+" (VaapiDevice; other backend fields such as QsvDevice and EnableEnhancedNvdecDecoder are unused)")
			}
		}
	}
	var decodeCodecs []string
	for _, item := range jf.ToSlice(m["HardwareDecodingCodecs"]) {
		if s, ok := item.(string); ok && s != "" {
			decodeCodecs = append(decodeCodecs, s)
		}
	}
	if len(decodeCodecs) > 0 {
		parts = append(parts, "decode_codecs=["+strings.Join(decodeCodecs, ", ")+"]")
	}
	var highBit []string
	if jf.GetBool(m, "EnableDecodingColorDepth10Hevc") {
		highBit = append(highBit, "10-bit HEVC")
	}
	if jf.GetBool(m, "EnableDecodingColorDepth10Vp9") {
		highBit = append(highBit, "10-bit VP9")
	}
	if jf.GetBool(m, "EnableDecodingColorDepth10HevcRext") {
		highBit = append(highBit, "10-bit HEVC RExt")
	}
	if jf.GetBool(m, "EnableDecodingColorDepth12HevcRext") {
		highBit = append(highBit, "12-bit HEVC RExt")
	}
	if len(highBit) > 0 {
		parts = append(parts, "high_bit_depth_decode=["+strings.Join(highBit, ", ")+"]")
	} else {
		parts = append(parts, "high_bit_depth_decode=none")
	}
	return strings.Join(parts, ", ")
}

func encodingInactiveDependencyNote(sectionKey string, changes []jf.ConfigChange, merged map[string]any) string {
	if !strings.EqualFold(sectionKey, "encoding") || len(changes) == 0 {
		return ""
	}
	hwType := strings.TrimSpace(jf.GetString(merged, "HardwareAccelerationType"))
	if hwType != "" && !strings.EqualFold(hwType, "none") {
		return ""
	}
	for _, ch := range changes {
		if strings.EqualFold(ch.Key, "HardwareAccelerationType") {
			return ""
		}
		if strings.HasPrefix(ch.Key, "HardwareDecoding") ||
			strings.HasPrefix(ch.Key, "EnableHardware") ||
			strings.HasPrefix(ch.Key, "EnableDecodingColorDepth") ||
			strings.HasPrefix(ch.Key, "Allow") ||
			strings.EqualFold(ch.Key, "QsvDevice") ||
			strings.EqualFold(ch.Key, "VaapiDevice") {
			return " Note: HardwareAccelerationType is 'none', so hardware decoding and encoding settings stay inactive until HardwareAccelerationType is set to one of amf, qsv, nvenc, vaapi, rkmpp, videotoolbox, or v4l2m2m."
		}
	}
	return ""
}

// canonicalConfigSectionKey maps unambiguous transcoding aliases such as
// "MediaEncoding" (Jellyfin's XML config filename) or "transcoding" to the
// REST section key "encoding", preserving all other keys as given.
func canonicalConfigSectionKey(key string) string {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return ""
	}
	if jf.IsRootConfigAliasKey(trimmed) {
		return "root"
	}
	switch strings.ToLower(trimmed) {
	case "mediaencoding", "transcoding", "encodingoptions":
		return "encoding"
	default:
		return trimmed
	}
}
