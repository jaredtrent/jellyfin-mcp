package tools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

var validRefreshModes = []string{
	"None", "ValidationOnly", "Default", "FullRefresh",
}

func normalizeRefreshMode(field, raw, def string) (string, *mcp.CallToolResult) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return def, nil
	}
	for _, valid := range validRefreshModes {
		if strings.EqualFold(trimmed, valid) {
			return valid, nil
		}
	}
	return "", jf.ErrResult("Invalid %s %q: valid values are None, ValidationOnly, Default, or FullRefresh.", field, raw)
}

func RegisterAdminLibraryTools(server *mcp.Server, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool) {
	full := enabled("jellyfin_library_manage", AnnotDestructiveOpenWorld)
	curate := !full && enabled("jellyfin_library_manage", annotCurateProbe)
	ro := enabled("jellyfin_library_manage", AnnotReadOnly)
	if !full && !curate && !ro {
		return
	}

	libActions := MultiActionCatalogs["jellyfin_library_manage"]
	schema := jf.WithEnums[jf.LibraryManageInput](map[string][]any{
		"action":                libActions.AllEnum(),
		"collection_type":       {"movies", "tvshows", "music", "musicvideos", "homevideos", "boxsets", "books", "mixed"},
		"metadata_refresh_mode": {"None", "ValidationOnly", "Default", "FullRefresh"},
		"image_refresh_mode":    {"None", "ValidationOnly", "Default", "FullRefresh"},
	})
	desc := "Manage libraries, scans, item refresh/deletion, and server folders: " +
		"list_folders (read-only: all libraries or folder_name for LibraryOptions; never call update_options to read), " +
		"available_options (read-only: fetchers per collection_type), " +
		"browse_drives/browse_directory (read-only: mounts and folder/file listings; use jellyfin_system_info storage for disk space), " +
		"scan (empty=all, item_id=immediate, path=monitor notice), " +
		"refresh_item (item_id required; FullRefresh+replace_all_*=false fills missing metadata/images; None skips metadata or images; replace_all_* refused under --disable-destructive), " +
		"delete_item (refused under --disable-destructive; deletes indexed items/files by item_id/item_ids, never by path), " +
		"add_folder (folder_name required; accepts path/paths, library_options, refresh_library), add_path, and --disable-destructive-refused remove_folder, remove_path, rename_folder, and update_options (TypeOptions merges by Type; other arrays replace whole list; edit paths with add_path/remove_path + scan)."
	annot := downgradeDestructive(enabled, "jellyfin_library_manage", AnnotDestructiveOpenWorld)

	switch {
	case curate:
		allowedActions := libActions.CurateEnum(ro)
		desc = "Inspect virtual library folders, scan libraries or changed server paths for new/updated media files, or refresh item metadata/images. Folder configuration, drive browsing, and item deletion require the admin-server toolset."
		keepProps := []string{"action", "folder_name", "item_id", "path", "metadata_refresh_mode", "image_refresh_mode", "regenerate_trickplay", "replace_all_metadata", "replace_all_images", "confirm"}
		enums := map[string][]any{
			"action":                allowedActions,
			"metadata_refresh_mode": {"None", "ValidationOnly", "Default", "FullRefresh"},
			"image_refresh_mode":    {"None", "ValidationOnly", "Default", "FullRefresh"},
		}
		if ro {
			keepProps = append(keepProps, "collection_type", "include_files", "include_directories")
			enums["collection_type"] = []any{"movies", "tvshows", "music", "musicvideos", "homevideos", "boxsets", "books", "mixed"}
			desc = "Inspect virtual library folders and available fetchers, browse server drives and directories, scan libraries or changed server paths, or refresh item metadata/images. Folder configuration and item deletion require the admin-server toolset."
		}
		schema = jf.WithEnumsFiltered[jf.LibraryManageInput](enums, keepProps)
	case !full && ro:
		schema = jf.WithEnumsFiltered[jf.LibraryManageInput](map[string][]any{
			"action":          libActions.ReadOnlyEnum(),
			"collection_type": {"movies", "tvshows", "music", "musicvideos", "homevideos", "boxsets", "books", "mixed"},
		}, []string{"action", "folder_name", "collection_type", "path", "include_files", "include_directories"})
		desc = "Inspect library virtual-folder configuration (list_folders), available metadata/image fetchers (available_options), or browse server drives and directories (admin). Library scans and item refreshes require manage-media or admin-server; folder editing and item deletion require the admin-server toolset."
		annot = AnnotReadOnly
	}

	mcp.AddTool(server, &mcp.Tool{
		Name:        "jellyfin_library_manage",
		Title:       "Library Management",
		InputSchema: schema,
		Description: desc,
		Annotations: annot,
	}, func(ctx context.Context, req *mcp.CallToolRequest, args jf.LibraryManageInput) (*mcp.CallToolResult, any, error) {
		switch {
		case curate:
			if res := libActions.RequireCurate(args.Action, ro); res != nil {
				return res, nil, nil
			}
		case !full && ro:
			if res := libActions.RequireReadOnly(args.Action); res != nil {
				return res, nil, nil
			}
		}
		switch args.Action {
		case "scan":
			return handleLibraryScan(ctx, client, args, enabled)
		case "refresh_item":
			return handleLibraryRefreshItem(ctx, req, client, args, enabled)
		case "delete_item":
			return handleLibraryDeleteItem(ctx, req, client, args, enabled)
		case "list_folders":
			return handleLibraryListFolders(ctx, client, args)
		case "available_options":
			return handleLibraryAvailableOptions(ctx, client, args)
		case "add_folder":
			return handleLibraryAddFolder(ctx, client, args)
		case "remove_folder":
			return handleLibraryRemoveFolder(ctx, req, client, args)
		case "add_path":
			return handleLibraryAddPath(ctx, client, args)
		case "remove_path":
			return handleLibraryRemovePath(ctx, req, client, args)
		case "rename_folder":
			return handleLibraryRenameFolder(ctx, req, client, args)
		case "update_options":
			return handleLibraryUpdateOptions(ctx, req, client, args)
		case "browse_drives":
			return handleLibraryBrowseDrives(ctx, client)
		case "browse_directory":
			return handleLibraryBrowseDirectory(ctx, client, args)
		default:
			return libActions.InvalidActionErr(args.Action), nil, nil
		}
	})
}

func handleLibraryScan(ctx context.Context, client jf.Client, args jf.LibraryManageInput, enabled func(string, *mcp.ToolAnnotations) bool) (*mcp.CallToolResult, any, error) {
	args.ItemID = strings.TrimSpace(args.ItemID)
	args.Path = strings.TrimSpace(args.Path)
	switch {
	case (args.ReplaceMetadata != nil && *args.ReplaceMetadata) || (args.ReplaceImages != nil && *args.ReplaceImages):
		return jf.ErrResult("A scan reads files and replaces no metadata or images. To replace them, use refresh_item with replace_all_metadata or replace_all_images."), nil, nil

	case args.ItemID != "" && args.Path != "":
		return jf.ErrResult("Give scan either item_id or path, not both: with item_id it scans that item right away, and with path it reports a change that Jellyfin reads after its library monitor delay."), nil, nil

	case args.ItemID != "":
		targetID, err := jf.ResolveLibraryID(ctx, client, args.ItemID)
		if err != nil {
			return jf.ResolveErrResult(err), nil, nil
		}
		params := url.Values{
			"MetadataRefreshMode": {"Default"},
			"ImageRefreshMode":    {"Default"},
		}
		if err := client.PostNoContent(ctx, fmt.Sprintf("/Items/%s/Refresh", jf.SanitizeID(targetID)), params, nil); err != nil {
			var apiErr *jf.APIError
			if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
				return jf.ErrResultWithHint(libraryItemLookupHint(enabled, true), "Item or library %q was not found.", args.ItemID), nil, nil
			}
			return jf.WriteErrResult("Failed to start the scan", err, "Check 'list_folders' (RefreshStatus) before starting another scan."), nil, nil
		}
		return jf.TextResult("Scan started. Jellyfin reads the files under this item again: it adds new items, updates changed ones, and removes those whose files are gone. Metadata providers run only for new or changed items and for items due for a refresh. The scan runs in the background. When the item is a library, list_folders shows the scan's state as the library's RefreshStatus (Queued, Active, or Idle) and its percent complete as RefreshProgress."), nil, nil

	case args.Path != "":
		var libs []struct {
			Name      string
			Locations []string
		}
		if err := client.Get(ctx, "/Library/VirtualFolders", nil, &libs); err != nil {
			return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
		}
		var library, holder, report string
		var folders []string
		for _, lib := range libs {
			for _, location := range lib.Locations {
				if sent, ok := pathUnder(args.Path, location); ok && (library == "" || len(location) > len(holder)) {
					library, holder, report = lib.Name, location, sent
				}
				folders = append(folders, fmt.Sprintf("'%s' (%s)", location, lib.Name))
			}
		}
		if library == "" {
			if len(folders) == 0 {
				return jf.ErrResult("'%s' isn't inside a library folder, because no library on the server has a folder. Use add_path to give a library a folder, or add_folder to create a library with one.", args.Path), nil, nil
			}
			return jf.ErrResult("'%s' isn't inside a library folder, so Jellyfin would ignore it. Give the path as the Jellyfin server sees it, with the same letter case, inside one of these folders: %s. To scan every library, leave path unset.", args.Path, strings.Join(folders, ", ")), nil, nil
		}
		body := map[string]any{"Updates": []map[string]any{{"Path": report}}}
		if err := client.PostNoContent(ctx, "/Library/Media/Updated", nil, body); err != nil {
			return jf.WriteErrResult("Failed to report the changed path", err, "Check 'list_folders' after the library monitor delay before retrying."), nil, nil
		}
		when := "After the server's library monitor delay, 60 seconds by default"
		var config struct{ LibraryMonitorDelay *int }
		if err := client.Get(ctx, "/System/Configuration", nil, &config); err == nil && config.LibraryMonitorDelay != nil {
			unit := "seconds"
			if *config.LibraryMonitorDelay == 1 {
				unit = "second"
			}
			when = fmt.Sprintf("After the server's library monitor delay of %d %s", *config.LibraryMonitorDelay, unit)
		}
		return jf.TextResult(fmt.Sprintf("Jellyfin queues a read of '%s' in the %s library. %s, it reads the nearest item at or above the path. That's the item at the path when one exists; otherwise it's the closest item above it, such as a show's season, or the library folder when nothing in between is an item, as with a movie's folder. The read runs in the background; new or updated files appear and removed files drop from the library when it finishes.", report, library, when)), nil, nil
	}

	if err := client.PostNoContent(ctx, "/Library/Refresh", nil, nil); err != nil {
		return jf.WriteErrResult("Failed to start library scan", err, "Check 'list_folders' (RefreshStatus) before starting another scan."), nil, nil
	}
	return jf.TextResult("Library scan started across all libraries. This runs in the background and may take several minutes; check list_folders (RefreshStatus and RefreshProgress) or jellyfin_server action=list_tasks to follow progress."), nil, nil
}

func handleLibraryRefreshItem(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.LibraryManageInput, enabled func(string, *mcp.ToolAnnotations) bool) (*mcp.CallToolResult, any, error) {
	args.ItemID = strings.TrimSpace(args.ItemID)
	if args.ItemID == "" {
		return jf.ErrResult("item_id is required for refresh_item."), nil, nil
	}
	metaMode, errRes := normalizeRefreshMode("metadata_refresh_mode", args.MetadataRefreshMode, "FullRefresh")
	if errRes != nil {
		return errRes, nil, nil
	}
	imgMode, errRes := normalizeRefreshMode("image_refresh_mode", args.ImageRefreshMode, "FullRefresh")
	if errRes != nil {
		return errRes, nil, nil
	}
	replaceMeta := args.ReplaceMetadata != nil && *args.ReplaceMetadata
	replaceImg := args.ReplaceImages != nil && *args.ReplaceImages
	if replaceMeta && metaMode != "FullRefresh" {
		return jf.ErrResult("replace_all_metadata=true requires metadata_refresh_mode='FullRefresh' (got %q).", metaMode), nil, nil
	}
	if replaceImg && imgMode != "FullRefresh" {
		return jf.ErrResult("replace_all_images=true requires image_refresh_mode='FullRefresh' (got %q).", imgMode), nil, nil
	}
	destructive := replaceMeta || replaceImg
	if destructive {
		if res := jf.DestructiveDisabledError(ctx); res != nil {
			return res, nil, nil
		}
	}
	resolved, resolveErrRes := resolveAdminItemOrLibrary(ctx, client, args.ItemID, true, destructive, enabled)
	if resolveErrRes != nil {
		return resolveErrRes, nil, nil
	}
	targetID, summary := resolved.id, resolved.summary
	var overwrite string
	if destructive {
		target := refreshScopeLabelWithCount(summary)
		switch {
		case replaceMeta && replaceImg:
			overwrite = "all existing metadata (including custom edits) and images"
		case replaceMeta:
			overwrite = "all existing metadata, including custom edits"
		default:
			overwrite = "all existing images"
		}
		trickNote := ""
		if args.RegenerateTrickplay != nil && *args.RegenerateTrickplay {
			trickNote = " and regenerate trickplay thumbnails"
		}
		warning := fmt.Sprintf("Refresh %s and overwrite %s%s?", target, overwrite, trickNote)
		if result := jf.DestructiveGate(ctx, req, args.Confirm, warning); result != nil {
			return result, nil, nil
		}
	}
	params := url.Values{
		"MetadataRefreshMode": {metaMode},
		"ImageRefreshMode":    {imgMode},
	}
	if replaceMeta {
		params.Set("ReplaceAllMetadata", "true")
	}
	if replaceImg {
		params.Set("ReplaceAllImages", "true")
	}
	if args.RegenerateTrickplay != nil {
		params.Set("RegenerateTrickplay", strconv.FormatBool(*args.RegenerateTrickplay))
	}
	if err := client.PostNoContent(ctx, fmt.Sprintf("/Items/%s/Refresh", jf.SanitizeID(targetID)), params, nil); err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
			return jf.ErrResultWithHint(libraryItemLookupHint(enabled, true), "Item %q was not found.", args.ItemID), nil, nil
		}
		return jf.WriteErrResult("Failed to refresh item", err, "Check the item with 'list_folders' before starting another refresh."), nil, nil
	}
	scope := fmt.Sprintf("'%s'", targetID)
	if summary.Name != "" {
		scope = refreshScopeLabelWithCount(summary)
	}
	trickSuffix := ""
	if args.RegenerateTrickplay != nil && *args.RegenerateTrickplay {
		trickSuffix = "; regenerate_trickplay=true"
	}
	if destructive {
		return jf.TextResult(fmt.Sprintf("Item refresh started for %s (MetadataRefreshMode=%s, ImageRefreshMode=%s%s; overwriting %s in the background).", scope, metaMode, imgMode, trickSuffix, overwrite)), nil, nil
	}
	imgHint := "pass replace_all_metadata or replace_all_images to overwrite existing values"
	if enabled != nil && enabled("jellyfin_images", AnnotReadOnly) {
		imgHint = "pass replace_all_metadata or replace_all_images, or use jellyfin_images, to replace existing ones"
	}
	return jf.TextResult(fmt.Sprintf("Item refresh started for %s (MetadataRefreshMode=%s, ImageRefreshMode=%s%s; existing metadata and images are kept and only missing fields are filled in; %s).", scope, metaMode, imgMode, trickSuffix, imgHint)), nil, nil
}

func handleLibraryDeleteItem(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.LibraryManageInput, enabled func(string, *mcp.ToolAnnotations) bool) (*mcp.CallToolResult, any, error) {
	rawSingle := strings.TrimSpace(args.ItemID)
	rawBatch := jf.SplitIDs(args.ItemIDs)
	if rawSingle != "" && len(rawBatch) > 0 {
		return jf.ErrResult("Conflicting parameters for delete_item: pass either item_id (single item) or item_ids (batch), not both."), nil, nil
	}
	var targets []string
	if len(rawBatch) > 0 {
		targets = rawBatch
	} else if rawSingle != "" {
		targets = []string{rawSingle}
	}
	if len(targets) == 0 {
		return jf.ErrResult("item_id (or item_ids for batch deletion) is required for delete_item."), nil, nil
	}
	if len(targets) > jf.MaxBatchItems {
		return jf.ErrResult("Too many items in one delete_item call (%d given; maximum %d per batch).", len(targets), jf.MaxBatchItems), nil, nil
	}
	if res := jf.DestructiveDisabledError(ctx); res != nil {
		return res, nil, nil
	}
	summaries := make([]itemSummary, 0, len(targets))
	resolvedIDs := make([]string, 0, len(targets))
	seenNorm := make(map[string]bool, len(targets))
	for _, rawT := range targets {
		resolved, resolveErrRes := resolveAdminItemOrLibrary(ctx, client, rawT, false, true, enabled)
		if resolveErrRes != nil {
			return resolveErrRes, nil, nil
		}
		resID, summary := resolved.id, resolved.summary
		norm := jf.NormalizeID(resID)
		if norm != "" && seenNorm[norm] {
			continue
		}
		if norm != "" {
			seenNorm[norm] = true
		}
		summary.ID = resID
		summaries = append(summaries, summary)
		resolvedIDs = append(resolvedIDs, resID)
	}
	var warning string
	if len(summaries) == 1 {
		warning = deleteSingleItemWarning(summaries[0])
	} else {
		warning = deleteBatchItemsWarning(summaries)
	}
	if result := jf.DestructiveGate(ctx, req, args.Confirm, warning); result != nil {
		return result, nil, nil
	}
	if len(resolvedIDs) == 1 {
		endpoint := fmt.Sprintf("/Items/%s", jf.SanitizeID(resolvedIDs[0]))
		if err := client.Del(ctx, endpoint, nil); err != nil {
			return jf.WriteErrResult("Failed to delete item", err, "Check whether the item still exists before retrying."), nil, nil
		}
		s := summaries[0]
		if s.Type == "BoxSet" {
			return jf.TextResult(fmt.Sprintf("Collection '%s' deleted permanently (member items remain in the library).", s.Name)), nil, nil
		}
		return jf.TextResult(formatDeletedSingleItemReply(s)), nil, nil
	}
	if err := client.Del(ctx, "/Items", url.Values{"ids": {jf.JoinIDs(resolvedIDs)}}); err != nil {
		return jf.WriteErrResult("Failed to delete items", err, "Check which items still exist before retrying."), nil, nil
	}
	return jf.TextResult(formatDeletedBatchItemsReply(summaries)), nil, nil
}

func handleLibraryBrowseDrives(ctx context.Context, client jf.Client) (*mcp.CallToolResult, any, error) {
	var drives []map[string]any
	if err := client.Get(ctx, "/Environment/Drives", nil, &drives); err != nil {
		return browseAPIErr("", err), nil, nil
	}
	rows := make([]map[string]any, 0, len(drives))
	for _, d := range drives {
		p := jf.GetString(d, "Path")
		n := jf.GetString(d, "Name")
		if p == "" {
			p = n
		}
		entry := map[string]any{"path": p}
		if n != "" && n != p {
			entry["name"] = n
		}
		rows = append(rows, entry)
	}
	return jf.TextResult(fmt.Sprintf("Server drives and mount roots (%d) (for disk capacity and free space, use jellyfin_system_info action=storage):\n\n%s", len(rows), jf.FormatJSON(rows))), nil, nil
}

func handleLibraryBrowseDirectory(ctx context.Context, client jf.Client, args jf.LibraryManageInput) (*mcp.CallToolResult, any, error) {
	dirPath := strings.TrimSpace(args.Path)
	if dirPath == "" {
		return jf.ErrResult("path is required for browse_directory."), nil, nil
	}
	incFiles := args.IncludeFiles == nil || *args.IncludeFiles
	incDirs := args.IncludeDirectories == nil || *args.IncludeDirectories
	if !incFiles && !incDirs {
		return jf.ErrResult("browse_directory requires at least one of include_files or include_directories to be true."), nil, nil
	}
	params := url.Values{
		"path":               {dirPath},
		"includeFiles":       {strconv.FormatBool(incFiles)},
		"includeDirectories": {strconv.FormatBool(incDirs)},
	}
	var contents []map[string]any
	if err := client.Get(ctx, "/Environment/DirectoryContents", params, &contents); err != nil {
		return browseAPIErr(dirPath, err), nil, nil
	}
	dirs, files := 0, 0
	rows := make([]map[string]any, 0, len(contents))
	for _, c := range contents {
		name := jf.GetString(c, "Name")
		typ := jf.GetString(c, "Type")
		fullPath := jf.GetString(c, "Path")
		switch typ {
		case "Directory":
			dirs++
		case "File":
			files++
		}
		row := map[string]any{
			"name": name,
			"type": typ,
		}
		if fullPath != "" && !isDirectChildPath(dirPath, name, fullPath) {
			row["path"] = fullPath
		}
		rows = append(rows, row)
	}
	return jf.TextResult(fmt.Sprintf("Directory contents of '%s' (%d entries: %d directories, %d files):\n\n%s", dirPath, len(rows), dirs, files, jf.FormatJSON(rows))), nil, nil
}

type itemSummary struct {
	ID                 string
	Name               string
	Type               string
	Path               string
	IsFolder           bool
	SizeBytes          int64
	ChildCount         int
	RecursiveItemCount int
}

func summarizeItemMap(item map[string]any) itemSummary {
	var sizeBytes int64
	for _, rawMS := range jf.ToSlice(item["MediaSources"]) {
		if ms := jf.ToMap(rawMS); ms != nil {
			sizeBytes += jf.GetInt64(ms, "Size")
		}
	}
	return itemSummary{
		ID:                 jf.GetString(item, "Id"),
		Name:               strings.TrimSpace(jf.GetString(item, "Name")),
		Type:               jf.GetString(item, "Type"),
		Path:               jf.GetString(item, "Path"),
		IsFolder:           jf.GetBool(item, "IsFolder"),
		SizeBytes:          sizeBytes,
		ChildCount:         jf.GetInt(item, "ChildCount"),
		RecursiveItemCount: jf.GetInt(item, "RecursiveItemCount"),
	}
}

func lookupItemSummary(ctx context.Context, client jf.Client, itemID string) (itemSummary, bool, error) {
	var item map[string]any
	userID, _ := client.GetUserID(ctx)
	params := url.Values{"Fields": {"Path,MediaSources,ChildCount,RecursiveItemCount"}}
	if userID != "" {
		params.Set("UserId", userID)
	}
	if err := client.Get(ctx, "/Items/"+jf.SanitizeID(itemID), params, &item); err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
			return itemSummary{}, true, err
		}
		return itemSummary{}, false, err
	}
	return summarizeItemMap(item), false, nil
}

type resolvedAdminTarget struct {
	id      string
	summary itemSummary
}

func finalizeAdminTarget(rawTarget, id string, sum itemSummary, notFound bool, lookupErr error, allowLibraries, requireIdentity bool, enabled func(string, *mcp.ToolAnnotations) bool) (resolvedAdminTarget, *mcp.CallToolResult) {
	if notFound {
		return resolvedAdminTarget{}, jf.ErrResultWithHint(libraryItemLookupHint(enabled, allowLibraries), "Item %q was not found.", rawTarget)
	}
	if requireIdentity && (lookupErr != nil || sum.Name == "") {
		return resolvedAdminTarget{}, jf.ErrResult("Could not identify item %q (%v); retry once Jellyfin responds, as destructive actions never proceed on an unidentified target.", rawTarget, lookupErrOrUnnamed(lookupErr))
	}
	return resolvedAdminTarget{id: id, summary: sum}, nil
}

// resolveAdminItemOrLibrary resolves rawTarget by item ID, library name (when
// allowLibraries is true), direct /Items/{id} lookup, or /Items title search.
func resolveAdminItemOrLibrary(ctx context.Context, client jf.Client, rawTarget string, allowLibraries, requireIdentity bool, enabled func(string, *mcp.ToolAnnotations) bool) (resolvedAdminTarget, *mcp.CallToolResult) {
	trimmed := strings.TrimSpace(rawTarget)
	if jf.IsJellyfinID(trimmed) {
		sum, nf, err := lookupItemSummary(ctx, client, trimmed)
		return finalizeAdminTarget(rawTarget, trimmed, sum, nf, err, allowLibraries, requireIdentity, enabled)
	}
	if allowLibraries {
		var libs []map[string]any
		if err := client.Get(ctx, "/Library/VirtualFolders", nil, &libs); err == nil && len(libs) > 0 {
			if lib, errRes := matchVirtualFolder(libs, trimmed); errRes == nil {
				libID := jf.GetString(lib, "ItemId")
				if libID != "" {
					sum, nf, lErr := lookupItemSummary(ctx, client, libID)
					return finalizeAdminTarget(rawTarget, libID, sum, nf, lErr, allowLibraries, requireIdentity, enabled)
				}
			}
		}
	}
	if !strings.ContainsAny(trimmed, " \t()") {
		sum, nf, err := lookupItemSummary(ctx, client, trimmed)
		if err == nil && sum.Name != "" {
			return resolvedAdminTarget{id: trimmed, summary: sum}, nil
		}
		if err != nil && !nf {
			var apiErr *jf.APIError
			if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest {
				return finalizeAdminTarget(rawTarget, trimmed, itemSummary{}, false, err, allowLibraries, requireIdentity, enabled)
			}
		}
	}

	userID, _ := client.GetUserID(ctx)
	searchParams := url.Values{
		"Recursive":  {"true"},
		"SearchTerm": {jf.StripTrailingYear(trimmed)},
		"Fields":     {"Path,MediaSources,ChildCount,RecursiveItemCount"},
		"Limit":      {"50"},
	}
	if userID != "" {
		searchParams.Set("UserId", userID)
	}
	var resp map[string]any
	if err := client.Get(ctx, "/Items", searchParams, &resp); err != nil {
		return finalizeAdminTarget(rawTarget, "", itemSummary{}, false, err, allowLibraries, requireIdentity, enabled)
	}
	var exact, fold, yearExact, yearFold []map[string]any
	var candidates []string
	for _, elem := range jf.ToSlice(resp["Items"]) {
		m := jf.ToMap(elem)
		if m == nil {
			continue
		}
		id := jf.GetString(m, "Id")
		name := strings.TrimSpace(jf.GetString(m, "Name"))
		typ := jf.GetString(m, "Type")
		if id == "" || name == "" {
			continue
		}
		year := jf.GetInt(m, "ProductionYear")
		withYear := name
		if year > 0 {
			withYear = fmt.Sprintf("%s (%d)", name, year)
		}
		label := fmt.Sprintf("'%s' (%s, id=%s)", withYear, typ, id)
		candidates = append(candidates, label)
		if name == trimmed {
			exact = append(exact, m)
		}
		if strings.EqualFold(name, trimmed) {
			fold = append(fold, m)
		}
		if year > 0 {
			if withYear == trimmed {
				yearExact = append(yearExact, m)
			}
			if strings.EqualFold(withYear, trimmed) {
				yearFold = append(yearFold, m)
			}
		}
	}
	pick := func(list []map[string]any) (map[string]any, bool) {
		if len(list) == 1 {
			return list[0], true
		}
		return nil, false
	}
	for _, group := range [][]map[string]any{yearExact, yearFold, exact, fold} {
		if chosen, ok := pick(group); ok {
			chosenID := jf.GetString(chosen, "Id")
			return resolvedAdminTarget{id: chosenID, summary: summarizeItemMap(chosen)}, nil
		}
		if len(group) > 1 {
			groupLabels := make([]string, 0, len(group))
			for _, g := range group {
				gn := jf.GetString(g, "Name")
				gy := jf.GetInt(g, "ProductionYear")
				if gy > 0 {
					gn = fmt.Sprintf("%s (%d)", gn, gy)
				}
				groupLabels = append(groupLabels, fmt.Sprintf("'%s' (%s, id=%s)", gn, jf.GetString(g, "Type"), jf.GetString(g, "Id")))
			}
			return resolvedAdminTarget{}, jf.ErrResult("Multiple items match %q (%s); pass the exact 32-character item ID or title with year.", trimmed, strings.Join(groupLabels, ", "))
		}
	}
	if len(candidates) > 0 {
		shown := candidates
		if len(shown) > 10 {
			shown = shown[:10]
		}
		return resolvedAdminTarget{}, jf.ErrResult("No exact item matches %q (closest matches: %s); pass an exact title or 32-character item ID.", trimmed, strings.Join(shown, ", "))
	}
	return finalizeAdminTarget(rawTarget, trimmed, itemSummary{}, true, nil, allowLibraries, requireIdentity, enabled)
}

func lookupErrOrUnnamed(err error) string {
	if err != nil {
		return err.Error()
	}
	return "Jellyfin returned no item name"
}

func libraryItemLookupHint(enabled func(string, *mcp.ToolAnnotations) bool, allowLibraries bool) string {
	hasSearch := enabled != nil && (enabled("jellyfin_search", AnnotReadOnly) || enabled("jellyfin_browse", AnnotReadOnly))
	if hasSearch && allowLibraries {
		return "Use jellyfin_search, jellyfin_browse, or list_folders to find valid item or library IDs."
	}
	if hasSearch {
		return "Use jellyfin_search or jellyfin_browse to find item IDs."
	}
	if allowLibraries {
		return "Use list_folders to check library names and IDs, or pass the exact item title or 32-character item ID."
	}
	return "Pass an exact item title (such as 'Title (2022)') or a valid 32-character item ID."
}

func browseAPIErr(dirPath string, err error) *mcp.CallToolResult {
	var apiErr *jf.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return jf.ErrResult("Jellyfin API error: %v. This action requires administrator privileges.", err)
		case http.StatusNotFound:
			if dirPath != "" {
				return jf.ErrResult("Directory '%s' was not found on the Jellyfin server (use list_folders or browse_drives to check valid server paths).", dirPath)
			}
		}
	}
	return jf.ErrResult("Jellyfin API error: %v", err)
}

func isDirectChildPath(dirPath, name, fullPath string) bool {
	if name == "" || fullPath == "" {
		return false
	}
	sep := "/"
	if windowsPath(dirPath) {
		sep = `\`
	}
	base := strings.TrimRight(dirPath, sep)
	return fullPath == base+sep+name
}

func itemTypeWord(itemType, fallback string) string {
	switch itemType {
	case "CollectionFolder", "UserView":
		return "library"
	case "BoxSet":
		return "collection"
	case "MusicAlbum":
		return "album"
	case "MusicArtist":
		return "artist"
	case "MusicVideo":
		return "music video"
	case "":
		return fallback
	default:
		return strings.ToLower(itemType)
	}
}

func refreshScopeLabel(name, itemType string, isFolder bool) string {
	switch itemType {
	case "CollectionFolder", "UserView":
		return fmt.Sprintf("library '%s' and every item in it", name)
	case "Series", "Season", "Folder", "BoxSet", "MusicAlbum", "MusicArtist":
		return fmt.Sprintf("%s '%s' and every item under it", itemTypeWord(itemType, "folder"), name)
	}
	if isFolder {
		return fmt.Sprintf("folder '%s' and every item under it", name)
	}
	if kind := itemTypeWord(itemType, ""); kind != "" {
		return fmt.Sprintf("%s '%s'", kind, name)
	}
	return fmt.Sprintf("'%s'", name)
}

func itemChildCountNumber(s itemSummary) int {
	if s.RecursiveItemCount > 0 {
		return s.RecursiveItemCount
	}
	return s.ChildCount
}

func refreshScopeLabelWithCount(s itemSummary) string {
	base := refreshScopeLabel(s.Name, s.Type, s.IsFolder)
	if cnt := itemChildCountNumber(s); cnt > 0 {
		return fmt.Sprintf("%s (%d child %s)", base, cnt, plural(cnt, "item", "items"))
	}
	return base
}

func deleteSingleItemWarning(s itemSummary) string {
	if s.Type == "BoxSet" {
		if cnt := itemChildCountNumber(s); cnt > 0 {
			return fmt.Sprintf("Delete collection '%s' (%d member %s) permanently? Member items and their files on disk stay in the library; there is no undo.", s.Name, cnt, plural(cnt, "item", "items"))
		}
		return fmt.Sprintf("Delete collection '%s' permanently? Member items and their files on disk stay in the library; there is no undo.", s.Name)
	}
	sizeClause := ""
	if s.SizeBytes > 0 {
		sizeClause = fmt.Sprintf(" (%s on disk)", jf.FormatByteSize(s.SizeBytes))
	}
	countClause := ""
	if cnt := itemChildCountNumber(s); cnt > 0 {
		countClause = fmt.Sprintf(" (%d child %s)", cnt, plural(cnt, "item", "items"))
	}
	recursive := s.IsFolder || s.Type == "Series" || s.Type == "Season" || s.Type == "Folder"
	if recursive {
		kind := itemTypeWord(s.Type, "folder")
		if s.Path != "" {
			return fmt.Sprintf("Delete %s '%s'%s and all media files under '%s'%s permanently? Every child item and its files on disk are deleted; there is no undo.", kind, s.Name, countClause, s.Path, sizeClause)
		}
		return fmt.Sprintf("Delete %s '%s'%s and all child items and files%s permanently? There is no undo.", kind, s.Name, countClause, sizeClause)
	}
	kind := itemTypeWord(s.Type, "")
	if s.Path != "" {
		if kind != "" {
			return fmt.Sprintf("Delete %s '%s' ('%s')%s permanently? Its file on disk is deleted and there is no undo.", kind, s.Name, s.Path, sizeClause)
		}
		return fmt.Sprintf("Delete '%s' ('%s')%s permanently? Its file on disk is deleted and there is no undo.", s.Name, s.Path, sizeClause)
	}
	if kind != "" {
		return fmt.Sprintf("Delete %s '%s' and its files%s permanently? There is no undo.", kind, s.Name, sizeClause)
	}
	return fmt.Sprintf("Delete '%s' and its files%s permanently? There is no undo.", s.Name, sizeClause)
}

func deleteBatchItemsWarning(summaries []itemSummary) string {
	lines := make([]string, 0, len(summaries))
	var totalBytes int64
	allBoxSets := true
	for _, s := range summaries {
		if s.Type != "BoxSet" {
			allBoxSets = false
		}
		totalBytes += s.SizeBytes
		kind := itemTypeWord(s.Type, "item")
		var meta []string
		if s.Path != "" {
			meta = append(meta, fmt.Sprintf("'%s'", s.Path))
		}
		if cnt := itemChildCountNumber(s); cnt > 0 {
			meta = append(meta, fmt.Sprintf("%d child %s", cnt, plural(cnt, "item", "items")))
		}
		if s.SizeBytes > 0 {
			meta = append(meta, jf.FormatByteSize(s.SizeBytes))
		}
		if len(meta) > 0 {
			lines = append(lines, fmt.Sprintf("'%s' (%s: %s)", s.Name, kind, strings.Join(meta, ", ")))
		} else {
			lines = append(lines, fmt.Sprintf("'%s' (%s)", s.Name, kind))
		}
	}
	if allBoxSets {
		return fmt.Sprintf("Delete %d collections (%s) permanently? Member items and their files on disk stay in the library; there is no undo.", len(summaries), strings.Join(lines, "; "))
	}
	sizeTotal := ""
	if totalBytes > 0 {
		sizeTotal = fmt.Sprintf(" freeing %s on disk", jf.FormatByteSize(totalBytes))
	}
	return fmt.Sprintf("Delete %d items permanently (%s)%s? Media files on disk for non-collection items are deleted and there is no undo.", len(summaries), strings.Join(lines, "; "), sizeTotal)
}

func formatDeletedSingleItemReply(s itemSummary) string {
	sizeClause := ""
	if s.SizeBytes > 0 {
		sizeClause = fmt.Sprintf(" (freed %s on disk)", jf.FormatByteSize(s.SizeBytes))
	}
	if s.Path != "" {
		return fmt.Sprintf("'%s' ('%s') deleted permanently%s.", s.Name, s.Path, sizeClause)
	}
	return fmt.Sprintf("'%s' deleted permanently%s.", s.Name, sizeClause)
}

func formatDeletedBatchItemsReply(summaries []itemSummary) string {
	var totalBytes int64
	parts := make([]string, 0, len(summaries))
	for _, s := range summaries {
		totalBytes += s.SizeBytes
		if s.Path != "" {
			parts = append(parts, fmt.Sprintf("'%s' ('%s')", s.Name, s.Path))
		} else {
			parts = append(parts, fmt.Sprintf("'%s'", s.Name))
		}
	}
	sizeClause := ""
	if totalBytes > 0 {
		sizeClause = fmt.Sprintf(" (freed %s on disk)", jf.FormatByteSize(totalBytes))
	}
	return fmt.Sprintf("Deleted %d items permanently: %s%s.", len(summaries), strings.Join(parts, ", "), sizeClause)
}
