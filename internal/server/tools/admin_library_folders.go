package tools

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

var validCollectionTypes = []string{
	"movies", "tvshows", "music", "musicvideos", "homevideos", "boxsets", "books", "mixed",
}

func handleLibraryListFolders(ctx context.Context, client jf.Client, args jf.LibraryManageInput) (*mcp.CallToolResult, any, error) {
	var folders []map[string]any
	if err := client.Get(ctx, "/Library/VirtualFolders", nil, &folders); err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	if filter := strings.TrimSpace(args.FolderName); filter != "" {
		lib, errRes := matchVirtualFolder(folders, filter)
		if errRes != nil {
			return errRes, nil, nil
		}
		detail := compactVirtualFolder(lib)
		if opts, ok := jf.AsConfigMap(lib["LibraryOptions"]); ok {
			detail["library_options"] = opts
		}
		return jf.TextResult(fmt.Sprintf("Library '%s' (ID: %s):\n\n%s", jf.GetString(lib, "Name"), jf.GetString(lib, "ItemId"), jf.FormatJSON(detail))), nil, nil
	}
	compact := make([]map[string]any, 0, len(folders))
	for _, f := range folders {
		compact = append(compact, compactVirtualFolder(f))
	}
	return jf.TextResult(fmt.Sprintf("Virtual folders (%d) (compact summary; pass folder_name to list_folders to inspect full LibraryOptions settings for one library):\n\n%s", len(compact), jf.FormatJSON(compact))), nil, nil
}

func handleLibraryAvailableOptions(ctx context.Context, client jf.Client, args jf.LibraryManageInput) (*mcp.CallToolResult, any, error) {
	colType := strings.ToLower(strings.TrimSpace(args.CollectionType))
	if colType != "" && !slices.Contains(validCollectionTypes, colType) {
		return jf.ErrResult("Invalid collection_type %q for available_options. Valid values: %s (or omit for all).", args.CollectionType, strings.Join(validCollectionTypes, ", ")), nil, nil
	}
	params := url.Values{}
	if colType != "" {
		params.Set("libraryContentType", colType)
	}
	var avail map[string]any
	if err := client.Get(ctx, "/Libraries/AvailableOptions", params, &avail); err != nil {
		return browseAPIErr("", err), nil, nil
	}
	projected := projectAvailableLibraryOptions(avail)
	header := "Available library fetchers and options"
	if colType != "" {
		header = fmt.Sprintf("Available library fetchers and options for collection_type=%q", colType)
	}
	return jf.TextResult(fmt.Sprintf("%s:\n\n%s", header, jf.FormatJSON(projected))), nil, nil
}

func handleLibraryAddFolder(ctx context.Context, client jf.Client, args jf.LibraryManageInput) (*mcp.CallToolResult, any, error) {
	name := strings.TrimSpace(args.FolderName)
	if name == "" {
		return jf.ErrResult("folder_name is required for add_folder."), nil, nil
	}
	colType := strings.ToLower(strings.TrimSpace(args.CollectionType))
	if colType != "" && !slices.Contains(validCollectionTypes, colType) {
		return jf.ErrResult("Invalid collection_type %q for add_folder. Valid values: %s (omit for mixed).", args.CollectionType, strings.Join(validCollectionTypes, ", ")), nil, nil
	}
	var allPaths []string
	if p := strings.TrimSpace(args.Path); p != "" {
		allPaths = append(allPaths, p)
	}
	for _, p := range args.Paths {
		if tp := strings.TrimSpace(p); tp != "" && !slices.Contains(allPaths, tp) {
			allPaths = append(allPaths, tp)
		}
	}
	var libOpts map[string]any
	if args.LibraryOptions != nil {
		rawOpts, ok := jf.AsConfigMap(args.LibraryOptions)
		if !ok {
			return jf.ErrResult("library_options for add_folder must be a JSON object of LibraryOptions fields."), nil, nil
		}
		if jf.HasPathInfosKey(rawOpts) {
			return jf.ErrResult("Pass initial folder paths in path or paths on add_folder rather than PathInfos inside library_options."), nil, nil
		}
		if len(rawOpts) > 0 {
			validated, err := jf.ValidateLibraryOptionsPatch(name, nil, rawOpts)
			if err != nil {
				return jf.ErrResult("%s", err), nil, nil
			}
			libOpts = validated
		}
	}
	params := url.Values{"name": {name}}
	if colType != "" {
		params.Set("collectionType", colType)
	}
	body := map[string]any{}
	if len(allPaths) > 0 || len(libOpts) > 0 {
		opts := make(map[string]any, len(libOpts)+1)
		for k, v := range libOpts {
			opts[k] = v
		}
		if len(allPaths) > 0 {
			pInfos := make([]map[string]any, len(allPaths))
			for i, p := range allPaths {
				pInfos[i] = map[string]any{"Path": p}
			}
			opts["PathInfos"] = pInfos
		}
		body["LibraryOptions"] = opts
	}
	refresh := len(allPaths) > 0
	if args.RefreshLibrary != nil {
		refresh = *args.RefreshLibrary
	}
	if refresh {
		params.Set("refreshLibrary", "true")
	} else if args.RefreshLibrary != nil {
		params.Set("refreshLibrary", "false")
	}
	if err := client.PostNoContent(ctx, "/Library/VirtualFolders", params, body); err != nil {
		return jf.WriteErrResult("Failed to add folder", err, "Check 'list_folders' to see whether the library was created before retrying."), nil, nil
	}
	if len(allPaths) == 0 {
		return jf.TextResult(fmt.Sprintf("Library '%s' created with no media paths. Use add_path to add one, then scan.", name)), nil, nil
	}
	scanClause := "A library scan was requested to import its media."
	if !refresh {
		scanClause = "No scan was started (refresh_library=false); run action=scan to import media."
	}
	if len(allPaths) == 1 {
		return jf.TextResult(fmt.Sprintf("Library '%s' created with path '%s'. %s", name, allPaths[0], scanClause)), nil, nil
	}
	return jf.TextResult(fmt.Sprintf("Library '%s' created with %d paths (%s). %s", name, len(allPaths), quoteSlice(allPaths), scanClause)), nil, nil
}

func handleLibraryRemoveFolder(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.LibraryManageInput) (*mcp.CallToolResult, any, error) {
	folderName := strings.TrimSpace(args.FolderName)
	if folderName == "" {
		return jf.ErrResult("folder_name is required for remove_folder."), nil, nil
	}
	if res := jf.DestructiveDisabledError(ctx); res != nil {
		return res, nil, nil
	}
	var folders []map[string]any
	if err := client.Get(ctx, "/Library/VirtualFolders", nil, &folders); err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	lib, errRes := matchVirtualFolder(folders, folderName)
	if errRes != nil {
		return errRes, nil, nil
	}
	canonName := jf.GetString(lib, "Name")
	libID := jf.GetString(lib, "ItemId")
	countClause := libraryIndexedItemCountClause(ctx, client, libID, "")
	if result := jf.DestructiveGate(ctx, req, args.Confirm, fmt.Sprintf("Remove library '%s'%s and its configuration? Its indexed catalog entries, custom metadata, and per-user watch state for items in this library leave Jellyfin, while media files on disk stay untouched.", canonName, countClause)); result != nil {
		return result, nil, nil
	}
	params := url.Values{"name": {canonName}}
	refresh := args.RefreshLibrary != nil && *args.RefreshLibrary
	if args.RefreshLibrary != nil {
		params.Set("refreshLibrary", strconv.FormatBool(refresh))
	}
	if err := client.Del(ctx, "/Library/VirtualFolders", params); err != nil {
		return jf.WriteErrResult("Failed to remove folder", err, "Check 'list_folders' to see whether the library still exists before retrying."), nil, nil
	}
	if refresh {
		return jf.TextResult(fmt.Sprintf("Library '%s' removed and library refresh started (media files on disk were kept).", canonName)), nil, nil
	}
	return jf.TextResult(fmt.Sprintf("Library '%s' removed (media files on disk were kept; run scan to clear any remaining library entries).", canonName)), nil, nil
}

func handleLibraryAddPath(ctx context.Context, client jf.Client, args jf.LibraryManageInput) (*mcp.CallToolResult, any, error) {
	folderName := strings.TrimSpace(args.FolderName)
	dirPath := strings.TrimSpace(args.Path)
	if folderName == "" || dirPath == "" {
		return jf.ErrResult("folder_name and path are required for add_path."), nil, nil
	}
	var folders []map[string]any
	if err := client.Get(ctx, "/Library/VirtualFolders", nil, &folders); err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	lib, errRes := matchVirtualFolder(folders, folderName)
	if errRes != nil {
		return errRes, nil, nil
	}
	canonName := jf.GetString(lib, "Name")
	if _, already := matchLibraryLocation(virtualFolderLocations(lib), dirPath); already {
		return jf.TextResult(fmt.Sprintf("Path '%s' is already attached to library '%s'; nothing changed.", dirPath, canonName)), nil, nil
	}
	body := map[string]any{
		"Name":     canonName,
		"PathInfo": map[string]any{"Path": dirPath},
	}
	var params url.Values
	refresh := args.RefreshLibrary != nil && *args.RefreshLibrary
	if args.RefreshLibrary != nil {
		params = url.Values{"refreshLibrary": {strconv.FormatBool(refresh)}}
	}
	if err := client.PostNoContent(ctx, "/Library/VirtualFolders/Paths", params, body); err != nil {
		return jf.WriteErrResult("Failed to add path", err, "Check 'list_folders' to see the library's current paths before retrying."), nil, nil
	}
	if refresh {
		return jf.TextResult(fmt.Sprintf("Path '%s' added to library '%s' and library scan started.", dirPath, canonName)), nil, nil
	}
	return jf.TextResult(fmt.Sprintf("Path '%s' added to library '%s' (no scan started; run action=scan with item_id='%s' or pass refresh_library=true to index media in the new path).", dirPath, canonName, canonName)), nil, nil
}

func handleLibraryRemovePath(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.LibraryManageInput) (*mcp.CallToolResult, any, error) {
	folderName := strings.TrimSpace(args.FolderName)
	dirPath := strings.TrimSpace(args.Path)
	if folderName == "" || dirPath == "" {
		return jf.ErrResult("folder_name and path are required for remove_path."), nil, nil
	}
	if res := jf.DestructiveDisabledError(ctx); res != nil {
		return res, nil, nil
	}
	var folders []map[string]any
	if err := client.Get(ctx, "/Library/VirtualFolders", nil, &folders); err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	lib, errRes := matchVirtualFolder(folders, folderName)
	if errRes != nil {
		return errRes, nil, nil
	}
	canonName := jf.GetString(lib, "Name")
	libID := jf.GetString(lib, "ItemId")
	locs := virtualFolderLocations(lib)
	matchedLoc, found := matchLibraryLocation(locs, dirPath)
	if !found {
		if len(locs) == 0 {
			return jf.ErrResult("Path '%s' is not attached to library '%s' (library '%s' currently has no folder paths).", dirPath, canonName, canonName), nil, nil
		}
		return jf.ErrResult("Path '%s' is not attached to library '%s' (current folder paths on '%s': %s).", dirPath, canonName, canonName, quoteSlice(locs)), nil, nil
	}
	countClause := libraryIndexedItemCountClause(ctx, client, libID, matchedLoc)
	if result := jf.DestructiveGate(ctx, req, args.Confirm, fmt.Sprintf("Remove path '%s' from library '%s'%s? Items under this path and their Jellyfin catalog metadata/watch entries leave the library on scan, while media files on disk stay untouched.", matchedLoc, canonName, countClause)); result != nil {
		return result, nil, nil
	}
	params := url.Values{
		"name": {canonName},
		"path": {matchedLoc},
	}
	refresh := args.RefreshLibrary != nil && *args.RefreshLibrary
	if args.RefreshLibrary != nil {
		params.Set("refreshLibrary", strconv.FormatBool(refresh))
	}
	if err := client.Del(ctx, "/Library/VirtualFolders/Paths", params); err != nil {
		return jf.WriteErrResult("Failed to remove path", err, "Check 'list_folders' to see the library's current paths before retrying."), nil, nil
	}
	if refresh {
		return jf.TextResult(fmt.Sprintf("Path '%s' removed from library '%s' and library scan started (files on disk were kept).", matchedLoc, canonName)), nil, nil
	}
	return jf.TextResult(fmt.Sprintf("Path '%s' removed from library '%s' (files on disk were kept; run scan if removed items still appear).", matchedLoc, canonName)), nil, nil
}

func handleLibraryRenameFolder(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.LibraryManageInput) (*mcp.CallToolResult, any, error) {
	folderName := strings.TrimSpace(args.FolderName)
	newName := strings.TrimSpace(args.NewName)
	if folderName == "" || newName == "" {
		return jf.ErrResult("folder_name (current name) and new_name are required for rename_folder."), nil, nil
	}
	if res := jf.DestructiveDisabledError(ctx); res != nil {
		return res, nil, nil
	}
	var folders []map[string]any
	if err := client.Get(ctx, "/Library/VirtualFolders", nil, &folders); err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	lib, errRes := matchVirtualFolder(folders, folderName)
	if errRes != nil {
		return errRes, nil, nil
	}
	canonName := jf.GetString(lib, "Name")
	libID := jf.NormalizeID(jf.GetString(lib, "ItemId"))
	if canonName == newName {
		return jf.TextResult(fmt.Sprintf("Library '%s' already has that name; nothing changed.", canonName)), nil, nil
	}
	for _, other := range folders {
		otherName := jf.GetString(other, "Name")
		otherID := jf.NormalizeID(jf.GetString(other, "ItemId"))
		if otherID != libID && strings.EqualFold(otherName, newName) {
			return jf.ErrResult("Cannot rename library '%s' to '%s': a library named '%s' already exists.", canonName, newName, otherName), nil, nil
		}
	}
	refresh := args.RefreshLibrary != nil && *args.RefreshLibrary
	scanNote := "no library scan will start"
	if refresh {
		scanNote = "a library scan will start afterward"
	}
	warning := fmt.Sprintf("Rename library '%s' to '%s' (%s)? Media files on disk stay untouched, while connected clients and name-based references will see the new library name.", canonName, newName, scanNote)
	if result := jf.DestructiveGate(ctx, req, args.Confirm, warning); result != nil {
		return result, nil, nil
	}
	params := url.Values{
		"name":    {canonName},
		"newName": {newName},
	}
	if args.RefreshLibrary != nil {
		params.Set("refreshLibrary", strconv.FormatBool(refresh))
	}
	if err := client.PostNoContent(ctx, "/Library/VirtualFolders/Name", params, nil); err != nil {
		return jf.WriteErrResult("Failed to rename library", err, "Check 'list_folders' to see the library's current name before retrying."), nil, nil
	}
	if refresh {
		return jf.TextResult(fmt.Sprintf("Library renamed from '%s' to '%s' and library scan started.", canonName, newName)), nil, nil
	}
	return jf.TextResult(fmt.Sprintf("Library renamed from '%s' to '%s' (no scan started).", canonName, newName)), nil, nil
}

func handleLibraryUpdateOptions(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.LibraryManageInput) (*mcp.CallToolResult, any, error) {
	folderName := strings.TrimSpace(args.FolderName)
	if folderName == "" {
		return jf.ErrResult("folder_name is required for update_options. Use list_folders to find library names."), nil, nil
	}
	if args.LibraryOptions == nil {
		return jf.ErrResult("library_options is required for update_options: provide a JSON object of LibraryOptions fields to update (use list_folders with folder_name to inspect current options; never call update_options to read settings)."), nil, nil
	}
	if prePatch, ok := jf.AsConfigMap(args.LibraryOptions); ok && jf.HasPathInfosKey(prePatch) {
		return jf.ErrResult("Library folder paths cannot be changed with update_options (PathInfos is managed separately); to move or change a library path, add the new path with action=add_path, remove the old path with action=remove_path, and run action=scan."), nil, nil
	}
	if res := jf.DestructiveDisabledError(ctx); res != nil {
		return res, nil, nil
	}
	patch, ok := jf.AsConfigMap(args.LibraryOptions)
	if !ok || len(patch) == 0 {
		return jf.ErrResult("library_options must be a non-empty JSON object of LibraryOptions fields to update (use list_folders with folder_name to inspect current options)."), nil, nil
	}
	var libs []map[string]any
	if err := client.Get(ctx, "/Library/VirtualFolders", nil, &libs); err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	lib, errRes := matchVirtualFolder(libs, folderName)
	if errRes != nil {
		return errRes, nil, nil
	}
	canonName := jf.GetString(lib, "Name")
	libID := jf.GetString(lib, "ItemId")
	current, hasCurrent := jf.AsConfigMap(lib["LibraryOptions"])
	if !hasCurrent || len(current) == 0 {
		return jf.ErrResult("Current LibraryOptions on library '%s' could not be read from Jellyfin, so update_options refused to post a partial object that would reset existing options. Retry once list_folders returns LibraryOptions for '%s'.", canonName, canonName), nil, nil
	}
	validatedPatch, err := jf.ValidateLibraryOptionsPatch(canonName, current, patch)
	if err != nil {
		return jf.ErrResult("%s", err), nil, nil
	}
	patch = validatedPatch
	merged, preservedTypes := jf.MergeLibraryOptions(current, patch)
	changes := jf.DiffConfig(current, merged)
	if len(changes) == 0 {
		return jf.TextResult(fmt.Sprintf("Library '%s' already has those options; nothing changed.", canonName)), nil, nil
	}
	preservedNote := "Other library options stay unchanged."
	if len(preservedTypes) > 0 {
		preservedNote = fmt.Sprintf("TypeOptions merged by Type (existing %s entries preserved); other library options stay unchanged.", strings.Join(preservedTypes, ", "))
	}
	warning := fmt.Sprintf("Update options for library '%s'? Changes: %s. %s", canonName, jf.FormatConfigChanges(changes), preservedNote)
	if result := jf.DestructiveGate(ctx, req, args.Confirm, warning); result != nil {
		return result, nil, nil
	}
	body := map[string]any{
		"Id":             libID,
		"LibraryOptions": merged,
	}
	if err := client.PostNoContent(ctx, "/Library/VirtualFolders/LibraryOptions", nil, body); err != nil {
		return jf.WriteErrResult("Failed to update library options", err, "Check 'list_folders' to see the library's current options before retrying."), nil, nil
	}
	if readback := verifyStoredLibraryOptions(ctx, client, libID, canonName, changes); readback != "" {
		return jf.TextResult(fmt.Sprintf("Library options updated for '%s' (%s).", canonName, readback)), nil, nil
	}
	return jf.TextResult(fmt.Sprintf("Library options updated for '%s' (%s).", canonName, jf.FormatConfigChanges(changes))), nil, nil
}

func pathUnder(path, folder string) (string, bool) {
	if folder == "" || path == "" {
		return path, false
	}
	if windowsPath(folder) {
		fRoot, fSegs, okF := cleanWindowsSegments(folder)
		pRoot, pSegs, okP := cleanWindowsSegments(path)
		if !okF || !okP || !strings.EqualFold(pRoot, fRoot) || len(pSegs) < len(fSegs) {
			return path, false
		}
		for i := range fSegs {
			if !strings.EqualFold(pSegs[i], fSegs[i]) {
				return path, false
			}
		}
		canonSegs := make([]string, 0, len(pSegs))
		canonSegs = append(canonSegs, fSegs...)
		canonSegs = append(canonSegs, pSegs[len(fSegs):]...)
		if len(canonSegs) == 0 {
			if strings.HasPrefix(fRoot, `\\`) {
				return fRoot, true
			}
			return fRoot + `\`, true
		}
		return fRoot + `\` + strings.Join(canonSegs, `\`), true
	}

	fSegs, okF := cleanPosixSegments(folder)
	pSegs, okP := cleanPosixSegments(path)
	if !okF || !okP || len(pSegs) < len(fSegs) {
		return path, false
	}
	for i := range fSegs {
		if pSegs[i] != fSegs[i] {
			return path, false
		}
	}
	if len(pSegs) == 0 {
		return "/", true
	}
	return "/" + strings.Join(pSegs, "/"), true
}

func windowsPath(folder string) bool {
	return strings.HasPrefix(folder, `\\`) || (len(folder) >= 2 && isWindowsDriveLetter(folder[0]) && folder[1] == ':')
}

func isWindowsDriveLetter(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func cleanPosixSegments(raw string) ([]string, bool) {
	if !strings.HasPrefix(raw, "/") {
		return nil, false
	}
	parts := strings.Split(raw[1:], "/")
	segs := make([]string, 0, len(parts))
	for _, seg := range parts {
		switch seg {
		case "", ".":
			continue
		case "..":
			if len(segs) == 0 {
				return nil, false
			}
			segs = segs[:len(segs)-1]
		default:
			segs = append(segs, seg)
		}
	}
	return segs, true
}

func cleanWindowsSegments(raw string) (string, []string, bool) {
	norm := strings.ReplaceAll(raw, "/", `\`)
	if strings.HasPrefix(norm, `\\`) {
		rest := norm[2:]
		parts := strings.Split(rest, `\`)
		if len(parts) < 2 || parts[0] == "" || parts[0] == "." || parts[0] == ".." ||
			parts[1] == "" || parts[1] == "." || parts[1] == ".." {
			return "", nil, false
		}
		root := `\\` + parts[0] + `\` + parts[1]
		segs := make([]string, 0, len(parts)-2)
		for _, seg := range parts[2:] {
			switch seg {
			case "", ".":
				continue
			case "..":
				if len(segs) == 0 {
					return "", nil, false
				}
				segs = segs[:len(segs)-1]
			default:
				segs = append(segs, seg)
			}
		}
		return root, segs, true
	}
	if len(norm) >= 2 && isWindowsDriveLetter(norm[0]) && norm[1] == ':' {
		if len(norm) > 2 && norm[2] != `\`[0] {
			// Reject drive-relative paths like "C:Movies".
			return "", nil, false
		}
		root := norm[:2]
		var rest string
		if len(norm) > 3 {
			rest = norm[3:]
		}
		parts := strings.Split(rest, `\`)
		segs := make([]string, 0, len(parts))
		for _, seg := range parts {
			switch seg {
			case "", ".":
				continue
			case "..":
				if len(segs) == 0 {
					return "", nil, false
				}
				segs = segs[:len(segs)-1]
			default:
				segs = append(segs, seg)
			}
		}
		return root, segs, true
	}
	return "", nil, false
}

func libraryIndexedItemCountClause(ctx context.Context, client jf.Client, libID, underPath string) string {
	if strings.TrimSpace(libID) == "" {
		return ""
	}
	userID, _ := client.GetUserID(ctx)
	if underPath == "" {
		params := url.Values{
			"ParentId":  {libID},
			"Recursive": {"true"},
			"Limit":     {"0"},
		}
		if userID != "" {
			params.Set("UserId", userID)
		}
		var resp map[string]any
		if err := client.Get(ctx, "/Items", params, &resp); err == nil && resp != nil {
			if rawTotal, hasTotal := resp["TotalRecordCount"]; hasTotal && rawTotal != nil {
				cnt := jf.GetInt(resp, "TotalRecordCount")
				return fmt.Sprintf(" (%d indexed %s)", cnt, plural(cnt, "item", "items"))
			}
		}
		return ""
	}
	params := url.Values{
		"ParentId":  {libID},
		"Recursive": {"true"},
		"Fields":    {"Path"},
		"Limit":     {"500"},
	}
	if userID != "" {
		params.Set("UserId", userID)
	}
	var resp map[string]any
	if err := client.Get(ctx, "/Items", params, &resp); err != nil || resp == nil {
		return ""
	}
	items := jf.ToSlice(resp["Items"])
	total := jf.GetInt(resp, "TotalRecordCount")
	matched := 0
	anyPath := false
	for _, elem := range items {
		m := jf.ToMap(elem)
		p := jf.GetString(m, "Path")
		if p != "" {
			anyPath = true
			if _, ok := pathUnder(p, underPath); ok {
				matched++
			}
		}
	}
	if !anyPath {
		return ""
	}
	if total > len(items) {
		return fmt.Sprintf(" (at least %d indexed %s at this path)", matched, plural(matched, "item", "items"))
	}
	return fmt.Sprintf(" (%d indexed %s at this path)", matched, plural(matched, "item", "items"))
}

func projectAvailableLibraryOptions(avail map[string]any) map[string]any {
	if len(avail) == 0 {
		return map[string]any{}
	}
	extractNames := func(raw any) []string {
		slice := jf.ToSlice(raw)
		out := make([]string, 0, len(slice))
		for _, elem := range slice {
			if s, ok := elem.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
				continue
			}
			if m := jf.ToMap(elem); m != nil {
				if n := jf.GetString(m, "Name"); n != "" {
					out = append(out, n)
				}
			}
		}
		return out
	}
	out := map[string]any{}
	for _, key := range []string{"MetadataSavers", "MetadataReaders", "SubtitleFetchers", "LyricFetchers", "MediaSegmentProviders"} {
		if names := extractNames(avail[key]); len(names) > 0 {
			out[key] = names
		}
	}
	var typeRows []map[string]any
	for _, elem := range jf.ToSlice(avail["TypeOptions"]) {
		tm := jf.ToMap(elem)
		if tm == nil {
			continue
		}
		row := map[string]any{"Type": jf.GetString(tm, "Type")}
		if mf := extractNames(tm["MetadataFetchers"]); len(mf) > 0 {
			row["MetadataFetchers"] = mf
		} else {
			row["MetadataFetchers"] = []string{}
		}
		if imf := extractNames(tm["ImageFetchers"]); len(imf) > 0 {
			row["ImageFetchers"] = imf
		} else {
			row["ImageFetchers"] = []string{}
		}
		if defImg := jf.ToSlice(tm["SupportedImageTypes"]); len(defImg) > 0 {
			row["SupportedImageTypes"] = defImg
		}
		typeRows = append(typeRows, row)
	}
	if typeRows != nil {
		out["TypeOptions"] = typeRows
	}
	return out
}

func compactVirtualFolder(lib map[string]any) map[string]any {
	locs := virtualFolderLocations(lib)
	if locs == nil {
		locs = []string{}
	}
	out := map[string]any{
		"name":            jf.GetString(lib, "Name"),
		"item_id":         jf.GetString(lib, "ItemId"),
		"collection_type": jf.GetString(lib, "CollectionType"),
		"locations":       locs,
	}
	if rs := jf.GetString(lib, "RefreshStatus"); rs != "" {
		out["refresh_status"] = rs
	}
	if rp, hasRP := lib["RefreshProgress"]; hasRP && rp != nil {
		out["refresh_progress"] = rp
	}
	return out
}

func virtualFolderLocations(lib map[string]any) []string {
	if s, ok := lib["Locations"].([]string); ok {
		return s
	}
	raw, ok := lib["Locations"].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if str, ok := v.(string); ok && str != "" {
			out = append(out, str)
		}
	}
	return out
}

func matchVirtualFolder(libs []map[string]any, query string) (map[string]any, *mcp.CallToolResult) {
	q := strings.TrimSpace(query)
	normQ := jf.NormalizeID(q)
	var ciMatches []map[string]any
	var available []string
	for _, lib := range libs {
		name := jf.GetString(lib, "Name")
		id := jf.GetString(lib, "ItemId")
		if name != "" {
			available = append(available, fmt.Sprintf("'%s'", name))
		}
		if name == q || (normQ != "" && jf.IsJellyfinID(q) && jf.NormalizeID(id) == normQ) {
			return lib, nil
		}
		if strings.EqualFold(name, q) {
			ciMatches = append(ciMatches, lib)
		}
	}
	if len(ciMatches) == 1 {
		return ciMatches[0], nil
	}
	if len(ciMatches) > 1 {
		return nil, jf.ErrResult("Multiple libraries match %q; pass the exact library name or ItemId from list_folders (%s).", query, strings.Join(available, ", "))
	}
	if len(available) == 0 {
		return nil, jf.ErrResult("Library '%s' not found (no libraries are configured on the server).", query)
	}
	return nil, jf.ErrResult("Library '%s' not found (available libraries: %s). Use list_folders to see libraries.", query, strings.Join(available, ", "))
}

func matchLibraryLocation(locs []string, query string) (string, bool) {
	q := strings.TrimSpace(query)
	for _, loc := range locs {
		if loc == q {
			return loc, true
		}
		if windowsPath(loc) {
			normLoc := strings.TrimRight(strings.ReplaceAll(loc, "/", `\`), `\`)
			normQ := strings.TrimRight(strings.ReplaceAll(q, "/", `\`), `\`)
			if strings.EqualFold(normLoc, normQ) {
				return loc, true
			}
		} else if strings.TrimRight(loc, "/") == strings.TrimRight(q, "/") && q != "/" {
			return loc, true
		}
	}
	return "", false
}

func quoteSlice(items []string) string {
	out := make([]string, len(items))
	for i, s := range items {
		out[i] = fmt.Sprintf("'%s'", s)
	}
	return strings.Join(out, ", ")
}

func verifyStoredLibraryOptions(ctx context.Context, client jf.Client, libID, canonName string, changes []jf.ConfigChange) string {
	var libs []map[string]any
	if err := client.Get(ctx, "/Library/VirtualFolders", nil, &libs); err != nil {
		return ""
	}
	var stored map[string]any
	for _, lib := range libs {
		if (libID != "" && jf.NormalizeID(jf.GetString(lib, "ItemId")) == jf.NormalizeID(libID)) || jf.GetString(lib, "Name") == canonName {
			stored, _ = jf.AsConfigMap(lib["LibraryOptions"])
			break
		}
	}
	if len(stored) == 0 {
		return ""
	}
	seen := make(map[string]bool, len(changes))
	parts := make([]string, 0, len(changes))
	for _, ch := range changes {
		key := ch.Key
		if idx := strings.IndexByte(key, '.'); idx >= 0 {
			key = key[:idx]
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		if val, ok := stored[key]; ok {
			parts = append(parts, fmt.Sprintf("%s=%v", key, val))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "stored " + strings.Join(parts, ", ")
}
