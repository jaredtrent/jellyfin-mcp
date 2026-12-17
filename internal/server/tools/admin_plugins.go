package tools

import (
	"cmp"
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

func registerPluginsTool(server *mcp.Server, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool) {
	ok, ro, annot := toolMode(enabled, "jellyfin_plugins", AnnotDestructiveOpenWorld, AnnotReadOnlyOpenWorld)
	if !ok {
		return
	}
	pluginActions := MultiActionCatalogs["jellyfin_plugins"]
	schema := jf.WithEnums[jf.PluginsInput](map[string][]any{"action": pluginActions.AllEnum()})
	desc := "Inspect, install, cancel_install, enable, disable, configure, or uninstall Jellyfin plugins and manage plugin repositories. --disable-destructive refuses disable, uninstall, cancel_install, update_config, set_repos, and install when replacing an already-installed plugin version (additive new install and enable stay available); under --disable-destructive, state refusal up front without calling list first (or call the refused action once without confirm), and never offer refused actions. Call list or list_packages first to inspect installed and catalog versions before answering update or rollback questions: list_packages fetches enabled repository manifests (versions, targetAbi compatibility, source repository, and installed/update status; filter with package_name, plugin_id, or repository_url), whereas list_repos reads configured repository entries without testing reachability. To roll back a plugin, look up the prior version in list_packages (pass package_name) and call install with package_name and version (gated and refused under --disable-destructive when replacing an installed plugin; the newer version stays Superseded until jellyfin_server restart; do not disable or uninstall first). No reset-to-defaults action exists (disable, enable, and uninstall keep stored plugin settings XML, and defaults are not exposed). Jellyfin provides no per-plugin live-apply flag when settings change (plugin configuration files hold settings only, not live-apply metadata): some plugins apply update_config immediately while others require jellyfin_server action='restart' (refused under --disable-destructive). Scheduled auto-updates use jellyfin_server set_task_triggers on 'Update Plugins'."
	if ro {
		schema = jf.WithEnumsFiltered[jf.PluginsInput](map[string][]any{"action": pluginActions.ReadOnlyEnum()}, []string{"action", "plugin_id", "package_name", "repository_url"})
		desc = "List installed plugins, read plugin configuration (with secret keys redacted), or inspect available catalog packages and configured repositories. list_packages fetches enabled repository manifests with versions, targetAbi compatibility, source repository, and installed/update status (filter with package_name, plugin_id, or repository_url), whereas list_repos reads configured repository entries without testing reachability. Jellyfin provides no per-plugin live-apply flag when settings change. Plugin installation, configuration, and repository writes require the admin-server toolset."
	}
	mcp.AddTool(server, &mcp.Tool{
		Name: "jellyfin_plugins", Title: "Plugins", InputSchema: schema, Description: desc, Annotations: annot,
	}, func(ctx context.Context, req *mcp.CallToolRequest, args jf.PluginsInput) (*mcp.CallToolResult, any, error) {
		if ro {
			if res := pluginActions.RequireReadOnly(args.Action); res != nil {
				return res, nil, nil
			}
		}
		switch args.Action {
		case "disable", "uninstall", "cancel_install", "update_config", "set_repos":
			if res := jf.DestructiveDisabledError(ctx); res != nil {
				return res, nil, nil
			}
		}
		args.PluginID = strings.TrimSpace(args.PluginID)
		args.Version = strings.TrimSpace(args.Version)
		args.PackageName = strings.TrimSpace(args.PackageName)
		args.AssemblyGUID = strings.TrimSpace(args.AssemblyGUID)
		args.RepoURL = strings.TrimSpace(args.RepoURL)

		switch args.Action {
		case "list":
			return handlePluginList(ctx, client), nil, nil
		case "enable":
			return handlePluginEnableDisable(ctx, req, client, args, false), nil, nil
		case "disable":
			return handlePluginEnableDisable(ctx, req, client, args, true), nil, nil
		case "uninstall":
			return handlePluginUninstall(ctx, req, client, args), nil, nil
		case "get_config":
			return handlePluginGetConfig(ctx, client, args), nil, nil
		case "list_packages":
			return listPluginPackages(ctx, client, args), nil, nil
		case "install":
			return handlePluginInstall(ctx, req, client, args), nil, nil
		case "cancel_install":
			return handlePluginCancelInstall(ctx, req, client, args), nil, nil
		case "update_config":
			return handlePluginUpdateConfig(ctx, req, client, args), nil, nil
		case "list_repos":
			return handlePluginListRepos(ctx, client), nil, nil
		case "set_repos":
			return handlePluginSetRepos(ctx, req, client, args), nil, nil
		default:
			return pluginActions.InvalidActionErr(args.Action), nil, nil
		}
	})
}

func handlePluginList(ctx context.Context, client jf.Client) *mcp.CallToolResult {
	plugins, errRes := fetchInstalledPlugins(ctx, client)
	if errRes != nil {
		return errRes
	}
	items := make([]map[string]any, 0, len(plugins))
	pendingRestart := 0
	for _, p := range plugins {
		status, canUninstall := jf.GetString(p, "Status"), pluginCanUninstall(p)
		row := map[string]any{
			"id": jf.GetString(p, "Id"), "name": jf.GetString(p, "Name"), "version": jf.GetString(p, "Version"),
			"status": status, "has_config": strings.TrimSpace(jf.GetString(p, "ConfigurationFileName")) != "",
			"can_uninstall": canUninstall, "built_in": !canUninstall,
		}
		if strings.EqualFold(status, "Restart") {
			row["status_note"] = "pending server restart"
			pendingRestart++
		}
		items = append(items, row)
	}
	header := fmt.Sprintf("Installed plugins (%d)", len(items))
	if pendingRestart > 0 {
		header = fmt.Sprintf("Installed plugins (%d; %d with status='Restart' pending server restart)", len(items), pendingRestart)
	}
	return jf.TextResult(fmt.Sprintf("%s:\n\n%s", header, jf.FormatJSON(items)))
}

func handlePluginListRepos(ctx context.Context, client jf.Client) *mcp.CallToolResult {
	var repos any
	if err := client.Get(ctx, "/Repositories", nil, &repos); err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err)
	}
	sanitizeRepoListURLs(repos)
	return jf.TextResult(fmt.Sprintf("Plugin repositories (configured list only; Enabled=true does not verify manifest reachability, so call action=list_packages to check fetched package counts per repository):\n\n%s", jf.FormatJSON(repos)))
}

func pluginCanUninstall(p map[string]any) bool {
	if raw, ok := p["CanUninstall"]; ok && raw != nil {
		if b, isBool := raw.(bool); isBool {
			return b
		}
	}
	return true
}

type resolvedPluginInfo struct {
	id, name, version, status string
	canUninstall, hasConfig   bool
}

func fetchInstalledPlugins(ctx context.Context, client jf.Client) ([]map[string]any, *mcp.CallToolResult) {
	var plugins []map[string]any
	if err := client.Get(ctx, "/Plugins", nil, &plugins); err != nil {
		return nil, jf.ErrResult("Jellyfin API error: %v", err)
	}
	return plugins, nil
}

func matchInstalledPlugins(plugins []map[string]any, idOrName string) []map[string]any {
	target := strings.TrimSpace(idOrName)
	normTarget := jf.NormalizeID(target)
	var matches []map[string]any
	for _, p := range plugins {
		pid, pname := jf.GetString(p, "Id"), strings.TrimSpace(jf.GetString(p, "Name"))
		if (normTarget != "" && jf.NormalizeID(pid) == normTarget) || (pname != "" && strings.EqualFold(pname, target)) {
			matches = append(matches, p)
		}
	}
	return matches
}

func pluginNotFoundErr(plugins []map[string]any, target string, nothingChanged bool) *mcp.CallToolResult {
	suffix := ""
	if nothingChanged {
		suffix = "; nothing changed"
	}
	sugClause := ""
	if sug := suggestClosestStrings(target, pluginDisplayNames(plugins), 4); len(sug) > 0 {
		sugClause = fmt.Sprintf(" Did you mean %s?", strings.Join(sug, ", "))
	}
	if jf.IsJellyfinID(target) {
		return jf.ErrResultWithHint("Call jellyfin_plugins with action='list' to find installed plugin GUIDs.", "No installed plugin has ID '%s'%s.%s", target, suffix, sugClause)
	}
	return jf.ErrResultWithHint("Call jellyfin_plugins with action='list' to inspect installed plugin names and GUIDs.", "No installed plugin matched '%s'%s.%s", target, suffix, sugClause)
}

func resolveInstalledPlugin(plugins []map[string]any, idOrName, version, action string) (*resolvedPluginInfo, *mcp.CallToolResult) {
	target := strings.TrimSpace(idOrName)
	matches := matchInstalledPlugins(plugins, target)
	if len(matches) == 0 {
		return nil, pluginNotFoundErr(plugins, target, true)
	}

	reqVer := strings.TrimSpace(version)
	var chosen map[string]any
	if reqVer != "" {
		for _, m := range matches {
			if strings.EqualFold(strings.TrimSpace(jf.GetString(m, "Version")), reqVer) {
				chosen = m
				break
			}
		}
		if chosen == nil {
			pname := cmp.Or(jf.GetString(matches[0], "Name"), target)
			return nil, jf.ErrResult("Plugin '%s' (%s) does not have version '%s' installed (installed versions: %s); nothing changed.", pname, jf.GetString(matches[0], "Id"), reqVer, formatInstalledPluginVersions(matches))
		}
	} else {
		if len(matches) > 1 {
			pname := cmp.Or(jf.GetString(matches[0], "Name"), target)
			return nil, jf.ErrResult("Multiple versions of plugin '%s' (%s) are installed (%s); pass version to choose one.", pname, jf.GetString(matches[0], "Id"), formatInstalledPluginVersions(matches))
		}
		chosen = matches[0]
	}

	info := &resolvedPluginInfo{
		id: jf.GetString(chosen, "Id"), name: cmp.Or(jf.GetString(chosen, "Name"), jf.GetString(chosen, "Id")),
		version: jf.GetString(chosen, "Version"), status: jf.GetString(chosen, "Status"),
		canUninstall: pluginCanUninstall(chosen), hasConfig: strings.TrimSpace(jf.GetString(chosen, "ConfigurationFileName")) != "",
	}
	if action == "uninstall" && !info.canUninstall {
		return nil, jf.ErrResult("'%s' is built into the server and cannot be uninstalled; use action='disable' instead to turn it off.", info.name)
	}
	return info, nil
}

func formatInstalledPluginVersions(matches []map[string]any) string {
	parts := make([]string, 0, len(matches))
	for _, m := range matches {
		v, st := jf.GetString(m, "Version"), jf.GetString(m, "Status")
		if st != "" {
			parts = append(parts, fmt.Sprintf("%s (%s)", v, st))
		} else {
			parts = append(parts, v)
		}
	}
	return strings.Join(parts, ", ")
}

func pluginDisplayNames(plugins []map[string]any) []string {
	seen := make(map[string]bool, len(plugins))
	out := make([]string, 0, len(plugins))
	for _, p := range plugins {
		n := strings.TrimSpace(jf.GetString(p, "Name"))
		if low := strings.ToLower(n); n != "" && !seen[low] {
			seen[low] = true
			out = append(out, n)
		}
	}
	return out
}

func resolvePluginActionTarget(ctx context.Context, client jf.Client, args jf.PluginsInput, actionName string) (*resolvedPluginInfo, *mcp.CallToolResult) {
	selector := cmp.Or(args.PluginID, args.PackageName)
	if selector == "" {
		return nil, jf.ErrResult("plugin_id (plugin GUID or display name) is required. Use 'list' to find installed plugins.")
	}
	plugins, errRes := fetchInstalledPlugins(ctx, client)
	if errRes != nil {
		return nil, errRes
	}
	return resolveInstalledPlugin(plugins, selector, args.Version, actionName)
}

func handlePluginEnableDisable(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.PluginsInput, isDisable bool) *mcp.CallToolResult {
	actionName, verb, targetStatus := "enable", "Enable", "Active"
	if isDisable {
		actionName, verb, targetStatus = "disable", "Disable", "Disabled"
	}
	resolved, errRes := resolvePluginActionTarget(ctx, client, args, actionName)
	if errRes != nil {
		return errRes
	}
	if strings.EqualFold(resolved.status, targetStatus) {
		return jf.TextResult(fmt.Sprintf("Plugin '%s' (version %s, ID %s) is already %s; nothing changed.", resolved.name, resolved.version, resolved.id, targetStatus))
	}
	if isDisable {
		warning := fmt.Sprintf("Disable plugin '%s' (version %s)? Its features stop working after the server restarts.", resolved.name, resolved.version)
		if result := jf.DestructiveGate(ctx, req, args.Confirm, warning); result != nil {
			return result
		}
	}
	postErr := client.PostNoContent(ctx, fmt.Sprintf("/Plugins/%s/%s/%s", jf.SanitizeID(resolved.id), jf.SanitizeID(resolved.version), verb), nil, nil)
	newStatus := ""
	if afterPlugins, afterErr := fetchInstalledPlugins(ctx, client); afterErr == nil {
		if afterInfo, _ := resolveInstalledPlugin(afterPlugins, resolved.id, resolved.version, actionName); afterInfo != nil {
			newStatus = afterInfo.status
		}
	}
	if postErr != nil {
		var apiErr *jf.APIError
		if !errors.As(postErr, &apiErr) || apiErr.StatusCode != http.StatusNotFound || !strings.EqualFold(newStatus, targetStatus) {
			return jf.WriteErrResult(fmt.Sprintf("Failed to %s plugin '%s'", actionName, resolved.name), postErr, "Call jellyfin_plugins action='list' before retrying.")
		}
	}
	statusClause := ""
	if newStatus != "" {
		statusClause = fmt.Sprintf(" (status: %s -> %s)", resolved.status, newStatus)
		if strings.EqualFold(resolved.status, newStatus) {
			statusClause = fmt.Sprintf(" (status: %s)", newStatus)
		}
	}
	return jf.TextResult(fmt.Sprintf("Plugin '%s' (version %s, ID %s) %sd%s. The change takes effect after a server restart. %s", resolved.name, resolved.version, resolved.id, actionName, statusClause, adminRestartGuidance(ctx)))
}

func handlePluginUninstall(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.PluginsInput) *mcp.CallToolResult {
	resolved, errRes := resolvePluginActionTarget(ctx, client, args, "uninstall")
	if errRes != nil {
		return errRes
	}
	warning := fmt.Sprintf("Uninstall plugin '%s' (version %s)? The removal completes after a server restart, while saved plugin settings stay on disk.", resolved.name, resolved.version)
	if result := jf.DestructiveGate(ctx, req, args.Confirm, warning); result != nil {
		return result
	}
	if err := client.Del(ctx, fmt.Sprintf("/Plugins/%s/%s", jf.SanitizeID(resolved.id), jf.SanitizeID(resolved.version)), nil); err != nil {
		return jf.WriteErrResult(fmt.Sprintf("Failed to uninstall plugin '%s'", resolved.name), err, "Call jellyfin_plugins action='list' before retrying.")
	}
	statusNote := "pending server restart"
	if afterPlugins, afterErr := fetchInstalledPlugins(ctx, client); afterErr == nil {
		if afterInfo, _ := resolveInstalledPlugin(afterPlugins, resolved.id, resolved.version, "enable"); afterInfo != nil && afterInfo.status != "" {
			statusNote = fmt.Sprintf("status: %s", afterInfo.status)
		} else if len(afterPlugins) > 0 {
			statusNote = "removed from /Plugins"
		}
	}
	return jf.TextResult(fmt.Sprintf("Plugin '%s' (version %s, ID %s) uninstalled (%s). %s", resolved.name, resolved.version, resolved.id, statusNote, adminRestartGuidance(ctx)))
}

type resolvedPluginConfigTarget struct {
	id, name string
	plugins  []map[string]any
}

func resolvePluginForConfig(ctx context.Context, client jf.Client, rawID string) (resolvedPluginConfigTarget, *mcp.CallToolResult) {
	var plugins []map[string]any
	if err := client.Get(ctx, "/Plugins", nil, &plugins); err != nil || len(plugins) == 0 {
		return resolvedPluginConfigTarget{id: rawID, name: rawID, plugins: plugins}, nil
	}
	if matches := matchInstalledPlugins(plugins, rawID); len(matches) > 0 {
		pid := jf.GetString(matches[0], "Id")
		return resolvedPluginConfigTarget{id: pid, name: cmp.Or(strings.TrimSpace(jf.GetString(matches[0], "Name")), pid), plugins: plugins}, nil
	}
	if jf.IsJellyfinID(rawID) {
		return resolvedPluginConfigTarget{plugins: plugins}, jf.ErrResultWithHint("Call jellyfin_plugins with action='list' to find installed plugin GUIDs.", "No installed plugin has ID '%s'.", rawID)
	}
	return resolvedPluginConfigTarget{plugins: plugins}, pluginNotFoundErr(plugins, rawID, false)
}

func pluginConfigReadErrWithList(plugins []map[string]any, pluginID string, err error) *mcp.CallToolResult {
	var apiErr *jf.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
		if matches := matchInstalledPlugins(plugins, pluginID); len(matches) > 0 {
			p := matches[0]
			return jf.ErrResult("Plugin '%s' (%s) is installed (status: %s) and has no configuration settings.", cmp.Or(jf.GetString(p, "Name"), pluginID), jf.GetString(p, "Id"), jf.GetString(p, "Status"))
		}
		if plugins != nil {
			return jf.ErrResultWithHint("Call jellyfin_plugins with action='list' to find installed plugin GUIDs.", "No installed plugin has ID '%s'.", pluginID)
		}
	}
	return jf.ErrResult("Jellyfin API error: %v", err)
}

func handlePluginGetConfig(ctx context.Context, client jf.Client, args jf.PluginsInput) *mcp.CallToolResult {
	if args.PluginID == "" {
		return jf.ErrResult("plugin_id is required. Use 'list' to find installed plugin IDs or names.")
	}
	target, errRes := resolvePluginForConfig(ctx, client, args.PluginID)
	if errRes != nil {
		return errRes
	}
	var config map[string]any
	if err := client.Get(ctx, fmt.Sprintf("/Plugins/%s/Configuration", jf.SanitizeID(target.id)), nil, &config); err != nil {
		return pluginConfigReadErrWithList(target.plugins, target.id, err)
	}
	redactedKeys := jf.RedactSecretsWithKeys(config)
	headerParts := []string{fmt.Sprintf("Configuration for plugin '%s' (%s)", target.name, target.id)}
	if len(redactedKeys) > 0 {
		headerParts = append(headerParts, fmt.Sprintf("redacted %d secret %s: %s", len(redactedKeys), plural(len(redactedKeys), "field", "fields"), strings.Join(redactedKeys, ", ")))
	}
	headerParts = append(headerParts, "Jellyfin does not report whether plugin setting changes apply live without a server restart")
	return jf.TextResult(fmt.Sprintf("%s:\n\n%s", strings.Join(headerParts, "; "), jf.FormatJSON(config)))
}

func handlePluginUpdateConfig(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.PluginsInput) *mcp.CallToolResult {
	if args.PluginID == "" {
		return jf.ErrResult("plugin_id is required for update_config. Use 'list' to find plugin IDs or names.")
	}
	if args.Config == nil {
		return jf.ErrResult("config is required for update_config. Use 'get_config' first to see available fields.")
	}
	patch, ok := jf.AsConfigMap(args.Config)
	if !ok || len(patch) == 0 {
		return jf.ErrResult("config must be a non-empty JSON object of plugin configuration fields.")
	}
	if redactedPaths := jf.FindRedactedPlaceholderPaths(patch); len(redactedPaths) > 0 {
		return jf.ErrResult("config contains the redacted placeholder %q on %s; omit unchanged secret fields or pass the new secret value, nothing changed.", jf.RedactedValue, strings.Join(redactedPaths, ", "))
	}
	target, errRes := resolvePluginForConfig(ctx, client, args.PluginID)
	if errRes != nil {
		return errRes
	}
	endpoint := fmt.Sprintf("/Plugins/%s/Configuration", jf.SanitizeID(target.id))
	var current map[string]any
	if err := client.Get(ctx, endpoint, nil, &current); err != nil {
		return pluginConfigReadErrWithList(target.plugins, target.id, err)
	}
	patch, err := jf.ValidatePluginConfigPatch(target.name, current, patch)
	if err != nil {
		return jf.ErrResult("%s", err)
	}
	merged := jf.MergeConfig(current, patch)
	changes := jf.DiffConfig(current, merged)
	if len(current) > 0 && len(changes) == 0 {
		return jf.TextResult(fmt.Sprintf("Plugin '%s' already has that configuration; nothing changed.", target.name))
	}
	changeSummary := jf.FormatConfigChanges(changes)
	warning := fmt.Sprintf("Update configuration for plugin '%s'? Settings: %s.", target.name, changeSummary)
	if len(current) > 0 {
		warning = fmt.Sprintf("Update configuration for plugin '%s'? Changes: %s. Other plugin settings stay unchanged.", target.name, changeSummary)
	}
	if result := jf.DestructiveGate(ctx, req, args.Confirm, warning); result != nil {
		return result
	}
	if err := client.PostNoContent(ctx, endpoint, nil, merged); err != nil {
		return jf.WriteErrResult(fmt.Sprintf("Failed to update configuration for plugin '%s'", target.name), err, "Call get_config before retrying.")
	}
	droppedNote := verifyPersistedConfigPatch(ctx, client, endpoint, merged)
	guidance := adminRestartGuidance(ctx)
	return jf.TextResult(fmt.Sprintf("Updated configuration for plugin '%s' (%s): %s.%s Jellyfin does not report whether a plugin applies setting changes live; %s", target.name, target.id, changeSummary, droppedNote, strings.ToLower(guidance[:1])+guidance[1:]))
}

func indexInstalledPlugins(plugins []map[string]any) (byGUID, byName map[string]map[string]any, totalUnique, builtinCount int) {
	byGUID = make(map[string]map[string]any, len(plugins))
	byName = make(map[string]map[string]any, len(plugins))
	seenIDs := make(map[string]bool, len(plugins))
	for _, p := range plugins {
		if gid := jf.NormalizeID(jf.GetString(p, "Id")); gid != "" {
			if !seenIDs[gid] {
				seenIDs[gid] = true
				if !pluginCanUninstall(p) {
					builtinCount++
				}
			}
			if prev, exists := byGUID[gid]; !exists || preferInstalledPlugin(p, prev) {
				byGUID[gid] = p
			}
		}
		if nm := strings.ToLower(strings.TrimSpace(jf.GetString(p, "Name"))); nm != "" {
			if prev, exists := byName[nm]; !exists || preferInstalledPlugin(p, prev) {
				byName[nm] = p
			}
		}
	}
	return byGUID, byName, len(seenIDs), builtinCount
}

func lookupInstalledPlugin(byGUID, byName map[string]map[string]any, guid, name string) map[string]any {
	if nGUID := jf.NormalizeID(guid); nGUID != "" {
		if inst := byGUID[nGUID]; inst != nil {
			return inst
		}
	}
	if name != "" {
		return byName[strings.ToLower(strings.TrimSpace(name))]
	}
	return nil
}

func handlePluginInstall(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.PluginsInput) *mcp.CallToolResult {
	if args.PackageName == "" && args.AssemblyGUID == "" {
		return jf.ErrResult("package_name is required for install. Use 'list_packages' to find available packages.")
	}
	if args.RepoURL != "" {
		validatedRepoURL, err := jf.ValidateExternalHTTPURL(args.RepoURL, "repository_url")
		if err != nil {
			return jf.ErrResult("%s; nothing changed.", err)
		}
		args.RepoURL = validatedRepoURL
	}
	var packages, plugins []map[string]any
	_ = client.Get(ctx, "/Packages", nil, &packages)
	if err := client.Get(ctx, "/Plugins", nil, &plugins); err != nil {
		if res := jf.DestructiveDisabledError(ctx); res != nil {
			return res
		}
	}
	var sysInfo map[string]any
	_ = client.Get(ctx, "/System/Info", nil, &sysInfo)
	serverVer := strings.TrimSpace(jf.GetString(sysInfo, "Version"))

	pkgName, resolvedVer, resolvedRepoName, resolvedRepoURL, resolvedGUID, resolvedABI := args.PackageName, args.Version, "", args.RepoURL, args.AssemblyGUID, ""
	if len(packages) > 0 {
		var matchedPkgs []map[string]any
		normGUID := jf.NormalizeID(args.AssemblyGUID)
		for _, p := range packages {
			name, guid := strings.TrimSpace(jf.GetString(p, "name")), strings.TrimSpace(jf.GetString(p, "guid"))
			if (normGUID == "" || jf.NormalizeID(guid) == normGUID) && (args.PackageName == "" || strings.EqualFold(name, args.PackageName)) {
				matchedPkgs = append(matchedPkgs, p)
			}
		}
		if len(matchedPkgs) == 0 {
			query := cmp.Or(args.PackageName, args.AssemblyGUID)
			return jf.ErrResult("Package '%s' was not found in enabled repositories; nothing changed.%s Call action='list_packages' to check exact package names.", query, closestCatalogNamesClause(packages, query, "Closest catalog packages"))
		}
		if len(matchedPkgs) > 1 && args.AssemblyGUID == "" {
			cands := make([]string, len(matchedPkgs))
			for i, mp := range matchedPkgs {
				cands[i] = fmt.Sprintf("%s (assembly_guid=%s)", jf.GetString(mp, "name"), jf.GetString(mp, "guid"))
			}
			return jf.ErrResult("Multiple catalog packages share the name '%s' (%s); pass assembly_guid to disambiguate, nothing changed.", args.PackageName, strings.Join(cands, ", "))
		}
		chosenPkg := matchedPkgs[0]
		pkgName = jf.GetString(chosenPkg, "name")
		resolvedGUID = cmp.Or(resolvedGUID, jf.GetString(chosenPkg, "guid"))
		parsedVers := parsePackageVersions(jf.ToSlice(chosenPkg["versions"]), serverVer)
		var availVers []string
		var chosenVer *packageVersionEntry
		for i := range parsedVers {
			pv := &parsedVers[i]
			if pv.Version != "" {
				availVers = append(availVers, pv.Version)
			}
			if args.RepoURL != "" && !matchesURLOrNameFilter(pv.RepositoryURL, pv.RepositoryName, args.RepoURL) {
				continue
			}
			if args.Version != "" {
				if strings.EqualFold(pv.Version, args.Version) {
					chosenVer = pv
					break
				}
			} else if chosenVer == nil && pv.Compatible {
				chosenVer = pv
			}
		}
		if args.Version == "" && chosenVer == nil && len(parsedVers) > 0 {
			chosenVer = &parsedVers[0]
		}
		if args.Version != "" && chosenVer == nil {
			return jf.ErrResult("Package '%s' has no version '%s' in the catalog (available versions: %s); nothing changed.", pkgName, args.Version, strings.Join(availVers, ", "))
		}
		if chosenVer != nil {
			resolvedVer, resolvedABI, resolvedRepoName = cmp.Or(resolvedVer, chosenVer.Version), chosenVer.TargetABI, chosenVer.RepositoryName
			resolvedRepoURL = cmp.Or(resolvedRepoURL, chosenVer.RepositoryURL)
		}
	}

	byGUID, byName, _, _ := indexInstalledPlugins(plugins)
	inst := lookupInstalledPlugin(byGUID, byName, resolvedGUID, pkgName)

	var versionPart, repoPart, abiNote string
	if resolvedVer != "" {
		versionPart = fmt.Sprintf(" (version %s)", resolvedVer)
	}
	switch {
	case args.RepoURL != "":
		repoPart = " from " + sanitizeRepoURL(args.RepoURL)
	case resolvedRepoName != "" && resolvedRepoURL != "":
		repoPart = fmt.Sprintf(" from '%s' (%s)", resolvedRepoName, sanitizeRepoURL(resolvedRepoURL))
	case resolvedRepoURL != "":
		repoPart = " from " + sanitizeRepoURL(resolvedRepoURL)
	}
	if resolvedABI != "" && serverVer != "" {
		if isABICompatible(resolvedABI, serverVer) {
			abiNote = fmt.Sprintf(" Target ABI %s is compatible with Jellyfin %s.", resolvedABI, serverVer)
		} else {
			abiNote = fmt.Sprintf(" Warning: target ABI %s exceeds running Jellyfin %s.", resolvedABI, serverVer)
		}
	}

	if inst != nil {
		warning := fmt.Sprintf("Install plugin package '%s'%s%s? Replaces '%s' %s with %s.%s Plugins run third-party code on the Jellyfin server, and a server restart is required to activate the new version.", pkgName, versionPart, repoPart, jf.GetString(inst, "Name"), jf.GetString(inst, "Version"), cmp.Or(resolvedVer, "latest"), abiNote)
		if result := jf.DestructiveGate(ctx, req, args.Confirm, warning); result != nil {
			return result
		}
	} else {
		warning := fmt.Sprintf("Install plugin package '%s'%s%s?%s Plugins run third-party code on the Jellyfin server, and a server restart may be required to finish installation.", pkgName, versionPart, repoPart, abiNote)
		if result := jf.ConfirmationGate(ctx, req, args.Confirm, warning); result != nil {
			return result
		}
	}

	params := url.Values{}
	if args.Version != "" {
		params.Set("version", args.Version)
	} else if resolvedVer != "" && len(packages) > 0 {
		params.Set("version", resolvedVer)
	}
	if args.RepoURL != "" {
		params.Set("repositoryUrl", args.RepoURL)
	}
	if args.AssemblyGUID != "" {
		params.Set("assemblyGuid", args.AssemblyGUID)
	}
	if err := client.PostNoContent(ctx, fmt.Sprintf("/Packages/Installed/%s", jf.SanitizeID(pkgName)), params, nil); err != nil {
		return jf.WriteErrResult(fmt.Sprintf("Failed to install package '%s'", pkgName), err, "Call list_packages or list before retrying.")
	}
	verDisplay := ""
	if resolvedVer != "" {
		verDisplay = " version " + resolvedVer
	}
	return jf.TextResult(fmt.Sprintf("Package '%s'%s installation started. %s", pkgName, verDisplay, adminRestartGuidance(ctx)))
}

func handlePluginCancelInstall(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.PluginsInput) *mcp.CallToolResult {
	selector := cmp.Or(args.PluginID, args.PackageName, args.AssemblyGUID)
	if selector == "" {
		return jf.ErrResult("Pass plugin_id, package_name, or assembly_guid to identify the in-progress installation to cancel.")
	}
	var installing []map[string]any
	if err := client.Get(ctx, "/Packages/Installing", nil, &installing); err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode != http.StatusNotFound {
			return jf.ErrResult("Jellyfin API error reading active installations: %v", err)
		}
	}
	pkgID, pkgLabel, verLabel := selector, selector, args.Version
	if installing != nil {
		if len(installing) == 0 {
			return jf.ErrResult("No plugin package installations are in progress right now; nothing changed.")
		}
		normSel := jf.NormalizeID(selector)
		var matched map[string]any
		var activeLabels []string
		for _, item := range installing {
			id, guid := strings.TrimSpace(jf.GetString(item, "Id")), strings.TrimSpace(jf.GetString(item, "AssemblyGuid"))
			name := cmp.Or(strings.TrimSpace(jf.GetString(item, "Name")), strings.TrimSpace(jf.GetString(item, "PackageName")))
			ver := strings.TrimSpace(jf.GetString(item, "Version"))
			if ver != "" {
				activeLabels = append(activeLabels, fmt.Sprintf("'%s' %s (id=%s)", name, ver, id))
			} else {
				activeLabels = append(activeLabels, fmt.Sprintf("'%s' (id=%s)", name, id))
			}
			if (normSel != "" && (jf.NormalizeID(id) == normSel || jf.NormalizeID(guid) == normSel)) || strings.EqualFold(id, selector) || (name != "" && strings.EqualFold(name, selector)) {
				matched = item
			}
		}
		if matched == nil {
			return jf.ErrResult("No in-progress installation matched '%s' (active installations: %s); nothing changed.", selector, strings.Join(activeLabels, ", "))
		}
		pkgID = cmp.Or(strings.TrimSpace(jf.GetString(matched, "Id")), pkgID)
		pkgLabel = cmp.Or(strings.TrimSpace(jf.GetString(matched, "Name")), pkgLabel)
		verLabel = cmp.Or(strings.TrimSpace(jf.GetString(matched, "Version")), verLabel)
	}
	verClause := ""
	if verLabel != "" {
		verClause = fmt.Sprintf(" (version %s)", verLabel)
	}
	warning := fmt.Sprintf("Cancel in-progress installation of '%s'%s? Downloaded files for this pending install are discarded.", pkgLabel, verClause)
	if result := jf.DestructiveGate(ctx, req, args.Confirm, warning); result != nil {
		return result
	}
	if err := client.Del(ctx, fmt.Sprintf("/Packages/Installing/%s", jf.SanitizeID(pkgID)), nil); err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
			return jf.ErrResult("Installation '%s' (%s) is no longer in progress (it may have already finished); call action='list' to check installed plugins.", pkgLabel, pkgID)
		}
		return jf.WriteErrResult(fmt.Sprintf("Failed to cancel installation '%s'", pkgLabel), err, "Check installed plugins with action='list' before retrying.")
	}
	return jf.TextResult(fmt.Sprintf("Cancelled in-progress installation of '%s'%s (ID %s).", pkgLabel, verClause, pkgID))
}

func handlePluginSetRepos(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.PluginsInput) *mcp.CallToolResult {
	if args.Repos == nil {
		return jf.ErrResult("repos is required for set_repos. Use 'list_repos' first, modify the array, then pass the full array. Format: [{\"Name\": \"...\", \"Url\": \"https://...\", \"Enabled\": true}].")
	}
	entries, errRes := validateAndNormalizeRepos(args.Repos)
	if errRes != nil {
		return errRes
	}
	normalized, nextAny := make([]map[string]any, len(entries)), make([]any, len(entries))
	for i, entry := range entries {
		m := entry.ToMap()
		normalized[i], nextAny[i] = m, m
	}
	var currentRepos []map[string]any
	if err := client.Get(ctx, "/Repositories", nil, &currentRepos); err != nil {
		return jf.ErrResult("Jellyfin API error: Failed to read current plugin repositories before updating: %v (nothing changed).", err)
	}
	if currentRepos != nil && reposEqual(currentRepos, nextAny) {
		return jf.TextResult("Plugin repositories already match the given list; nothing changed.")
	}
	if result := jf.DestructiveGate(ctx, req, args.Confirm, formatRepoWarning(currentRepos, nextAny)); result != nil {
		return result
	}
	if err := client.PostNoContent(ctx, "/Repositories", nil, normalized); err != nil {
		return jf.WriteErrResult("Failed to set plugin repositories", err, "Call list_repos before retrying.")
	}
	var savedRepos []map[string]any
	if err := client.Get(ctx, "/Repositories", nil, &savedRepos); err == nil && savedRepos != nil {
		sanitizeRepoListURLs(savedRepos)
		return jf.TextResult(fmt.Sprintf("Plugin repositories updated (%d configured; installed plugins stay installed when a repository is disabled or removed):\n\n%s", len(savedRepos), jf.FormatJSON(savedRepos)))
	}
	sanitizeRepoListURLs(normalized)
	return jf.TextResult(fmt.Sprintf("Plugin repositories updated (%d configured):\n\n%s", len(normalized), jf.FormatJSON(normalized)))
}

type packageVersionEntry struct {
	Version        string `json:"version"`
	TargetABI      string `json:"target_abi,omitempty"`
	Compatible     bool   `json:"compatible"`
	RepositoryName string `json:"repository_name,omitempty"`
	RepositoryURL  string `json:"repository_url,omitempty"`
	Timestamp      string `json:"timestamp,omitempty"`
	Changelog      string `json:"changelog,omitempty"`
}

type packageCatalogEntry struct {
	Name                    string                `json:"name"`
	GUID                    string                `json:"guid,omitempty"`
	Category                string                `json:"category,omitempty"`
	Owner                   string                `json:"owner,omitempty"`
	Summary                 string                `json:"summary,omitempty"`
	Overview                string                `json:"overview,omitempty"`
	Description             string                `json:"description,omitempty"`
	LatestVersion           string                `json:"latest_version,omitempty"`
	LatestCompatibleVersion string                `json:"latest_compatible_version,omitempty"`
	TargetABI               string                `json:"target_abi,omitempty"`
	Incompatible            bool                  `json:"incompatible_with_server,omitempty"`
	RepositoryName          string                `json:"repository_name,omitempty"`
	RepositoryURL           string                `json:"repository_url,omitempty"`
	VersionCount            int                   `json:"version_count"`
	Installed               bool                  `json:"installed,omitempty"`
	InstalledVersion        string                `json:"installed_version,omitempty"`
	InstalledStatus         string                `json:"installed_status,omitempty"`
	UpdateAvailable         bool                  `json:"update_available,omitempty"`
	PreviousVersion         string                `json:"previous_version,omitempty"`
	RollbackNote            string                `json:"rollback_note,omitempty"`
	Versions                []packageVersionEntry `json:"versions,omitempty"`
}

type repoPackageSummary struct {
	Name         string `json:"name"`
	URL          string `json:"url"`
	Enabled      bool   `json:"enabled"`
	PackageCount int    `json:"package_count"`
	Note         string `json:"note,omitempty"`
}

type packageCatalogReport struct {
	ServerVersion           string                `json:"server_version,omitempty"`
	TotalCatalogCount       int                   `json:"total_catalog_count,omitempty"`
	ReturnedCount           int                   `json:"returned_count"`
	NotInstalledCount       int                   `json:"not_installed_count,omitempty"`
	InstalledInCatalogCount int                   `json:"installed_in_catalog_count,omitempty"`
	UpdatesAvailable        []string              `json:"updates_available,omitempty"`
	InstalledUpToDate       []string              `json:"installed_up_to_date,omitempty"`
	BuiltinOrUncataloged    []string              `json:"builtin_or_uncataloged_installed,omitempty"`
	Repositories            []repoPackageSummary  `json:"repositories,omitempty"`
	Categories              map[string]int        `json:"categories,omitempty"`
	FilterNote              string                `json:"filter_note,omitempty"`
	Packages                []packageCatalogEntry `json:"packages"`
}

type pluginCatalog struct {
	packages, installedList, rawRepos []map[string]any
	serverVersion                     string
	byGUID, byName                    map[string]map[string]any
	totalInstalled, builtinTotal      int
	allEntries                        []packageCatalogEntry
	allRawVersions                    [][]packageVersionEntry
	repoCountsByURL, repoCountsByName map[string]int
	discoveredRepos                   []repoPackageSummary
	categoryCounts, categoryNotInst   map[string]int
	updatesAvailable, installedUpTo   []string
	builtinOrUncataloged              []string
}

func parsePackageVersions(rawVers []any, serverVersion string) []packageVersionEntry {
	parsed := make([]packageVersionEntry, 0, len(rawVers))
	for _, rv := range rawVers {
		vm := jf.ToMap(rv)
		if vm == nil {
			continue
		}
		ver := cmp.Or(strings.TrimSpace(jf.GetString(vm, "version")), strings.TrimSpace(jf.GetString(vm, "VersionNumber")))
		abi := jf.GetString(vm, "targetAbi")
		parsed = append(parsed, packageVersionEntry{
			Version: ver, TargetABI: abi, Compatible: isABICompatible(abi, serverVersion),
			RepositoryName: jf.GetString(vm, "repositoryName"), RepositoryURL: jf.GetString(vm, "repositoryUrl"),
			Timestamp: jf.GetString(vm, "timestamp"), Changelog: truncateAtWord(jf.GetString(vm, "changelog"), 90),
		})
	}
	return parsed
}

func closestCatalogNamesClause(packages []map[string]any, query, label string) string {
	names := make([]string, 0, len(packages))
	for _, p := range packages {
		if n := strings.TrimSpace(jf.GetString(p, "name")); n != "" {
			names = append(names, n)
		}
	}
	if sug := suggestClosestStrings(query, names, 5); len(sug) > 0 {
		return fmt.Sprintf(" %s: %s.", label, strings.Join(sug, ", "))
	}
	return ""
}

func slimPackageVersions(vers []packageVersionEntry, installedVer, previousVer string) []packageVersionEntry {
	if len(vers) <= 6 {
		return vers
	}
	keep := make([]packageVersionEntry, 0, 6)
	seen := make(map[string]bool, 6)
	add := func(pv packageVersionEntry) {
		if key := strings.ToLower(pv.Version); key != "" && !seen[key] {
			seen[key] = true
			keep = append(keep, pv)
		}
	}
	for i := 0; i < len(vers) && len(keep) < 3; i++ {
		add(vers[i])
	}
	for _, pv := range vers {
		if pv.Compatible {
			add(pv)
			break
		}
	}
	for _, pv := range vers {
		if (installedVer != "" && strings.EqualFold(pv.Version, installedVer)) || (previousVer != "" && strings.EqualFold(pv.Version, previousVer)) {
			add(pv)
		}
	}
	return keep
}

func loadPluginCatalog(ctx context.Context, client jf.Client) (*pluginCatalog, *mcp.CallToolResult) {
	cat := &pluginCatalog{
		repoCountsByURL: make(map[string]int), repoCountsByName: make(map[string]int),
		categoryCounts: make(map[string]int), categoryNotInst: make(map[string]int),
	}
	if err := client.Get(ctx, "/Packages", nil, &cat.packages); err != nil {
		return nil, jf.ErrResult("Jellyfin API error: %v", err)
	}
	_ = client.Get(ctx, "/Plugins", nil, &cat.installedList)
	var sysInfo map[string]any
	_ = client.Get(ctx, "/System/Info", nil, &sysInfo)
	cat.serverVersion = strings.TrimSpace(jf.GetString(sysInfo, "Version"))
	_ = client.Get(ctx, "/Repositories", nil, &cat.rawRepos)
	cat.byGUID, cat.byName, cat.totalInstalled, cat.builtinTotal = indexInstalledPlugins(cat.installedList)
	cat.projectEntries()
	return cat, nil
}

func (c *pluginCatalog) projectEntries() {
	c.allEntries = make([]packageCatalogEntry, 0, len(c.packages))
	c.allRawVersions = make([][]packageVersionEntry, 0, len(c.packages))
	seenRepoURLs, matchedInstalledIDs := make(map[string]bool), make(map[string]bool)

	for _, p := range c.packages {
		name, guid, cat := jf.GetString(p, "name"), jf.GetString(p, "guid"), jf.GetString(p, "category")
		if cat != "" {
			c.categoryCounts[cat]++
		}
		parsedVers := parsePackageVersions(jf.ToSlice(p["versions"]), c.serverVersion)
		pkgSeenURL, pkgSeenName := make(map[string]bool), make(map[string]bool)
		for _, pv := range parsedVers {
			if uKey := strings.ToLower(strings.TrimSpace(pv.RepositoryURL)); uKey != "" && !pkgSeenURL[uKey] {
				pkgSeenURL[uKey] = true
				c.repoCountsByURL[uKey]++
				if !seenRepoURLs[uKey] {
					seenRepoURLs[uKey] = true
					c.discoveredRepos = append(c.discoveredRepos, repoPackageSummary{Name: pv.RepositoryName, URL: pv.RepositoryURL, Enabled: true})
				}
			}
			if nKey := strings.ToLower(strings.TrimSpace(pv.RepositoryName)); nKey != "" && !pkgSeenName[nKey] {
				pkgSeenName[nKey] = true
				c.repoCountsByName[nKey]++
			}
		}

		inst := lookupInstalledPlugin(c.byGUID, c.byName, guid, name)
		if inst != nil {
			if gid := jf.NormalizeID(jf.GetString(inst, "Id")); gid != "" {
				matchedInstalledIDs[gid] = true
			}
		} else if cat != "" {
			c.categoryNotInst[cat]++
		}

		overview := strings.TrimSpace(strings.Join(strings.Fields(jf.GetString(p, "overview")), " "))
		if strings.Trim(overview, ". ") == "" {
			overview = ""
		}
		rawDesc := jf.GetString(p, "description")
		desc := truncateAtWord(rawDesc, jf.SummaryMaxLen)
		if strings.EqualFold(desc, overview) {
			desc = ""
		}
		compactSummary := truncateAtWord(overview, 75)
		if overview == "" || (strings.Contains(strings.ToLower(rawDesc), "metadata") && !strings.Contains(strings.ToLower(overview), "metadata")) {
			compactSummary = truncateAtWord(rawDesc, 75)
		}

		entry := packageCatalogEntry{
			Name: name, GUID: guid, Category: cat, Owner: jf.GetString(p, "owner"),
			Summary: compactSummary, Overview: overview, Description: desc,
			VersionCount: len(parsedVers), Installed: inst != nil,
		}
		if len(parsedVers) > 0 {
			v0 := parsedVers[0]
			entry.LatestVersion, entry.TargetABI, entry.Incompatible = v0.Version, v0.TargetABI, !v0.Compatible
			entry.RepositoryName, entry.RepositoryURL = v0.RepositoryName, v0.RepositoryURL
			for _, pv := range parsedVers {
				if pv.Compatible {
					entry.LatestCompatibleVersion = pv.Version
					break
				}
			}
		}
		if inst != nil {
			instVer, instStatus := jf.GetString(inst, "Version"), jf.GetString(inst, "Status")
			entry.InstalledVersion, entry.InstalledStatus = instVer, instStatus
			if entry.LatestCompatibleVersion != "" && compareDotVersions(entry.LatestCompatibleVersion, instVer) > 0 {
				entry.UpdateAvailable = true
				repoLabel := entry.RepositoryName
				if repoLabel == "" && entry.RepositoryURL != "" {
					repoLabel = sanitizeRepoURL(entry.RepositoryURL)
				}
				c.updatesAvailable = append(c.updatesAvailable, fmt.Sprintf("%s (%s): %s -> %s (targetAbi %s, %s)", name, instStatus, instVer, entry.LatestCompatibleVersion, entry.TargetABI, repoLabel))
			} else {
				c.installedUpTo = append(c.installedUpTo, fmt.Sprintf("%s: v%s (%s)", name, instVer, instStatus))
			}
			for _, pv := range parsedVers {
				if pv.Version != "" && compareDotVersions(pv.Version, instVer) < 0 {
					entry.PreviousVersion = pv.Version
					break
				}
			}
		}
		c.allEntries = append(c.allEntries, entry)
		c.allRawVersions = append(c.allRawVersions, parsedVers)
	}

	seenInstIDs := make(map[string]bool)
	for _, inst := range c.installedList {
		gid := jf.NormalizeID(jf.GetString(inst, "Id"))
		if gid == "" || seenInstIDs[gid] || matchedInstalledIDs[gid] {
			continue
		}
		seenInstIDs[gid] = true
		p := c.byGUID[gid]
		kind := "not in enabled repositories"
		if !pluginCanUninstall(p) {
			kind = "built into server"
		}
		c.builtinOrUncataloged = append(c.builtinOrUncataloged, fmt.Sprintf("%s %s (%s)", jf.GetString(p, "Name"), jf.GetString(p, "Version"), kind))
	}
}

func (c *pluginCatalog) filterEntries(ctx context.Context, pkgFilter, idFilter, repoFilter string) []packageCatalogEntry {
	hasFilter := pkgFilter != "" || idFilter != "" || repoFilter != ""
	normIDFilter := jf.NormalizeID(idFilter)
	restartFlagNote := ""
	if jf.DestructiveDisabled(ctx) {
		restartFlagNote = " (--disable-destructive is active on this connection, so version-replacing install and jellyfin_server restart are refused here; perform the restart from the Jellyfin Dashboard or server host)"
	}

	filtered := make([]packageCatalogEntry, 0, len(c.allEntries))
	for i, entry := range c.allEntries {
		vers := c.allRawVersions[i]
		if pkgFilter != "" && !strings.Contains(strings.ToLower(entry.Name), strings.ToLower(pkgFilter)) {
			continue
		}
		if idFilter != "" && (normIDFilter == "" || jf.NormalizeID(entry.GUID) != normIDFilter) && !strings.Contains(strings.ToLower(entry.Name), strings.ToLower(idFilter)) {
			continue
		}
		if repoFilter != "" {
			var matchedRepoVers []packageVersionEntry
			for _, pv := range vers {
				if matchesURLOrNameFilter(pv.RepositoryURL, pv.RepositoryName, repoFilter) {
					matchedRepoVers = append(matchedRepoVers, pv)
				}
			}
			if len(matchedRepoVers) == 0 {
				continue
			}
			vers = matchedRepoVers
			entry.LatestVersion, entry.TargetABI, entry.Incompatible = vers[0].Version, vers[0].TargetABI, !vers[0].Compatible
			entry.RepositoryName, entry.RepositoryURL, entry.VersionCount = vers[0].RepositoryName, vers[0].RepositoryURL, len(vers)
		}
		switch {
		case !hasFilter:
			entry.Owner, entry.Overview, entry.Description, entry.RepositoryURL = "", "", "", ""
			if entry.LatestCompatibleVersion == entry.LatestVersion {
				entry.LatestCompatibleVersion = ""
			}
		case pkgFilter != "" || idFilter != "":
			entry.Summary = ""
			if entry.Installed && entry.PreviousVersion != "" {
				entry.RollbackNote = fmt.Sprintf("Installed version is %s; the version immediately before %s in the catalog is %s. To roll back, call action=install with package_name=%q and version=%q (do not disable or uninstall first); %s stays Superseded until jellyfin_server restart activates %s%s.", entry.InstalledVersion, entry.InstalledVersion, entry.PreviousVersion, entry.Name, entry.PreviousVersion, entry.InstalledVersion, entry.PreviousVersion, restartFlagNote)
			}
			entry.Versions = slimPackageVersions(vers, entry.InstalledVersion, entry.PreviousVersion)
		default:
			entry.Owner, entry.Overview, entry.Description = "", "", ""
		}
		if strings.TrimSpace(entry.RepositoryURL) != "" {
			entry.RepositoryURL = sanitizeRepoURL(entry.RepositoryURL)
		}
		for j := range entry.Versions {
			if strings.TrimSpace(entry.Versions[j].RepositoryURL) != "" {
				entry.Versions[j].RepositoryURL = sanitizeRepoURL(entry.Versions[j].RepositoryURL)
			}
		}
		filtered = append(filtered, entry)
	}
	return filtered
}

func (c *pluginCatalog) buildRepoSummaries(repoFilter string) ([]repoPackageSummary, []repoPackageSummary) {
	repoSummaries := make([]repoPackageSummary, 0, len(c.rawRepos))
	addedRepoURLs := make(map[string]bool)
	for _, r := range c.rawRepos {
		rName, rURL, enabled := jf.GetString(r, "Name"), jf.GetString(r, "Url"), repoEnabled(r)
		uKey, nKey := strings.ToLower(strings.TrimSpace(rURL)), strings.ToLower(strings.TrimSpace(rName))
		cnt := c.repoCountsByURL[uKey]
		if cnt == 0 && nKey != "" {
			cnt = c.repoCountsByName[nKey]
		}
		summary := repoPackageSummary{Name: rName, URL: rURL, Enabled: enabled, PackageCount: cnt}
		if enabled && cnt == 0 {
			summary.Note = "0 packages returned in /Packages (manifest may be unreachable or empty)"
		} else if !enabled {
			summary.Note = "repository is disabled"
		}
		repoSummaries = append(repoSummaries, summary)
		if uKey != "" {
			addedRepoURLs[uKey] = true
		}
	}
	for _, dr := range c.discoveredRepos {
		if uKey := strings.ToLower(strings.TrimSpace(dr.URL)); uKey != "" && !addedRepoURLs[uKey] {
			dr.PackageCount = c.repoCountsByURL[uKey]
			repoSummaries = append(repoSummaries, dr)
		}
	}
	var scopedRepos []repoPackageSummary
	for i := range repoSummaries {
		rawURL := repoSummaries[i].URL
		if strings.TrimSpace(rawURL) != "" {
			repoSummaries[i].URL = sanitizeRepoURL(rawURL)
		}
		if repoFilter != "" && matchesURLOrNameFilter(rawURL, repoSummaries[i].Name, repoFilter) {
			scopedRepos = append(scopedRepos, repoSummaries[i])
		}
	}
	return repoSummaries, scopedRepos
}

func listPluginPackages(ctx context.Context, client jf.Client, args jf.PluginsInput) *mcp.CallToolResult {
	cat, errRes := loadPluginCatalog(ctx, client)
	if errRes != nil {
		return errRes
	}
	pkgFilter, idFilter, repoFilter := strings.TrimSpace(args.PackageName), strings.TrimSpace(args.PluginID), strings.TrimSpace(args.RepoURL)
	filtered := cat.filterEntries(ctx, pkgFilter, idFilter, repoFilter)
	repoSummaries, scopedRepos := cat.buildRepoSummaries(repoFilter)

	if pkgFilter == "" && idFilter == "" && repoFilter == "" {
		installedInCatalog := 0
		for _, e := range cat.allEntries {
			if e.Installed {
				installedInCatalog++
			}
		}
		notInstalledCount := len(cat.allEntries) - installedInCatalog
		catParts := make([]string, 0, len(cat.categoryCounts))
		for k, v := range cat.categoryCounts {
			catParts = append(catParts, fmt.Sprintf("%s (%d total, %d not installed)", k, v, cat.categoryNotInst[k]))
		}
		sort.Strings(catParts)
		report := packageCatalogReport{
			ServerVersion: cat.serverVersion, TotalCatalogCount: len(cat.allEntries), ReturnedCount: len(filtered),
			NotInstalledCount: notInstalledCount, InstalledInCatalogCount: installedInCatalog,
			UpdatesAvailable: cat.updatesAvailable, InstalledUpToDate: cat.installedUpTo,
			BuiltinOrUncataloged: cat.builtinOrUncataloged, Repositories: repoSummaries, Categories: cat.categoryCounts,
			FilterNote: "Categories group catalog packages by media type (no separate 'Metadata' category exists); metadata-provider plugins sit across MoviesAndShows, Music, Books, and Anime, so filter client-side by category and summary and state the filter rule used.",
			Packages:   filtered,
		}
		serverPart, catSummary := "", ""
		if cat.serverVersion != "" {
			serverPart = " for Jellyfin " + cat.serverVersion
		}
		if len(catParts) > 0 {
			catSummary = "; media-type categories: " + strings.Join(catParts, ", ") + " (metadata providers span multiple categories; state any client-side filter rule used)"
		}
		return jf.TextResult(fmt.Sprintf("Available catalog packages (%d across %d repositories%s: %d catalog packages not installed, %d catalog packages installed; %d total plugins installed including %d built-in; %d with updates available%s):\n\n%s",
			len(filtered), len(repoSummaries), serverPart, notInstalledCount, installedInCatalog, cat.totalInstalled, cat.builtinTotal, len(cat.updatesAvailable), catSummary, jf.FormatJSON(report)))
	}

	filteredReport := packageCatalogReport{ServerVersion: cat.serverVersion, ReturnedCount: len(filtered), Repositories: scopedRepos, Packages: filtered}
	if len(filtered) == 0 {
		filteredReport.Repositories = repoSummaries
		sugNote := closestCatalogNamesClause(cat.packages, cmp.Or(pkgFilter, idFilter), "Closest catalog package names")
		filteredReport.FilterNote = "No catalog packages matched the filter." + sugNote + " Check configured repository names and URLs in repositories, or call list_packages without filters to list all catalog packages."
	}
	var filterParts []string
	if pkgFilter != "" {
		filterParts = append(filterParts, fmt.Sprintf("package_name=%q", pkgFilter))
	}
	if idFilter != "" {
		filterParts = append(filterParts, fmt.Sprintf("plugin_id=%q", idFilter))
	}
	if repoFilter != "" {
		filterParts = append(filterParts, fmt.Sprintf("repository_url=%q", repoFilter))
	}
	return jf.TextResult(fmt.Sprintf("Available packages matching %s (%d package(s)):\n\n%s", strings.Join(filterParts, ", "), len(filtered), jf.FormatJSON(filteredReport)))
}

func preferInstalledPlugin(candidate, current map[string]any) bool {
	candActive, currActive := strings.EqualFold(jf.GetString(candidate, "Status"), "Active"), strings.EqualFold(jf.GetString(current, "Status"), "Active")
	if candActive != currActive {
		return candActive
	}
	return compareDotVersions(jf.GetString(candidate, "Version"), jf.GetString(current, "Version")) > 0
}
