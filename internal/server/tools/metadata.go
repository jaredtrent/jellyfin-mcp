package tools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

var metadataSearchTypes = []string{
	"Book", "BoxSet", "Movie", "MusicAlbum", "MusicArtist", "MusicVideo", "Person", "Series", "Trailer",
}

func registerMetadataTool(server *mcp.Server, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool) {
	ok, ro, annot := toolMode(enabled, "jellyfin_metadata", AnnotDestructiveOpenWorld, AnnotReadOnlyOpenWorld)
	if !ok {
		return
	}
	metaActions := MultiActionCatalogs["jellyfin_metadata"]
	schema := jf.WithEnums[jf.MetadataInput](map[string][]any{
		"action": metaActions.AllEnum(),
	})
	desc := "Search providers (search; not Episode/Season/Audio), inspect editor options and item locks/tags/provider_ids (editor_info), list linkable provider keys (external_ids), list -ptN/-cdN parts (additional_parts), re-identify items (apply), set folder content_type, edit fields on one item (update, including top-level name and BoxSet display_order) or across multiple items (batch_update; [] clears lists, fields.add_tags/remove_tags/add_genres/remove_genres/add_studios/remove_studios edit lists per item), or merge/split video editions (merge_versions/split_versions; use jellyfin_collections for film sets). All metadata writes except dry_run=true previews are refused under --disable-destructive."
	if ro {
		schema = jf.WithEnumsFiltered[jf.MetadataInput](map[string][]any{"action": metaActions.ReadOnlyEnum()}, []string{
			"action", "item_id", "search_type", "search_query", "search_year",
			"search_language", "include_disabled_providers", "provider_name", "provider_ids",
		})
		if prop, ok := schema.Properties["item_id"]; ok && prop != nil {
			prop.Description = "32-hex item ID from search or browse (editor_info, external_ids, additional_parts, or search seed)"
		}
		desc = "Search online metadata providers (search; 9 item types, not Episode/Season/Audio), inspect editor option lists and current item locks/metadata (editor_info; requires elevated user), list supported external provider keys an item can link to (external_ids; not stored IDs, requires elevated user), or list sequential multi-part video files (additional_parts). Applying provider matches, editing metadata fields, and merging or splitting versions require the manage-media toolset."
	}
	mcp.AddTool(server, &mcp.Tool{
		Name:        "jellyfin_metadata",
		Title:       "Metadata & Versions",
		InputSchema: schema,
		Description: desc,
		Annotations: annot,
	}, func(ctx context.Context, req *mcp.CallToolRequest, args jf.MetadataInput) (*mcp.CallToolResult, any, error) {
		if ro {
			if res := metaActions.RequireReadOnly(args.Action); res != nil {
				return res, nil, nil
			}
		}
		args.ItemID = strings.TrimSpace(args.ItemID)
		switch args.Action {
		case "search":
			return handleMetadataSearch(ctx, client, args), nil, nil
		case "apply":
			return handleMetadataApply(ctx, req, client, args), nil, nil
		case "content_type":
			return handleMetadataContentType(ctx, req, client, args), nil, nil
		case "update":
			return handleMetadataUpdate(ctx, req, client, args), nil, nil
		case "batch_update":
			return handleMetadataBatchUpdate(ctx, req, client, args), nil, nil
		case "editor_info":
			return handleMetadataEditorInfo(ctx, client, args), nil, nil
		case "external_ids":
			return handleMetadataExternalIDs(ctx, client, args), nil, nil
		case "additional_parts":
			return handleMetadataAdditionalParts(ctx, client, args), nil, nil
		case "merge_versions":
			return handleMetadataMergeVersions(ctx, req, client, args), nil, nil
		case "split_versions":
			return handleMetadataSplitVersions(ctx, req, client, args), nil, nil
		default:
			return metaActions.InvalidActionErr(args.Action), nil, nil
		}
	})
}

func handleMetadataSearch(ctx context.Context, client jf.Client, args jf.MetadataInput) *mcp.CallToolResult {
	rawType := strings.TrimSpace(args.SearchType)
	args.SearchQuery = strings.TrimSpace(args.SearchQuery)
	args.ProviderName = strings.TrimSpace(args.ProviderName)
	args.SearchLanguage = strings.TrimSpace(args.SearchLanguage)
	if rawType == "" {
		return jf.ErrResult("search_type is required. Valid search_type options: %s", strings.Join(metadataSearchTypes, ", "))
	}
	switch strings.ToLower(rawType) {
	case "episode", "season":
		return jf.ErrResult("Jellyfin has no remote provider search endpoint for %s items; episodes and seasons inherit provider matching from their parent Series (re-identify the parent Series with search_type='Series', edit episode numbering or display_order with action='update', or refresh the item).", rawType)
	case "audio":
		return jf.ErrResult("Jellyfin has no remote provider search endpoint for Audio tracks; search the parent album or artist with search_type='MusicAlbum' or 'MusicArtist'.")
	}
	matchedType := ""
	for _, valid := range metadataSearchTypes {
		if strings.EqualFold(rawType, valid) {
			matchedType = valid
			break
		}
	}
	if matchedType == "" {
		return jf.ErrResult("search_type %q is not valid. Valid search_type options: %s", rawType, strings.Join(metadataSearchTypes, ", "))
	}
	searchPIDs := make(map[string]string)
	for k, v := range args.ProviderIDs {
		ck := providerIDKey(k)
		tv := strings.TrimSpace(v)
		if ck != "" && tv != "" {
			searchPIDs[ck] = tv
		}
	}
	if args.SearchQuery == "" && len(searchPIDs) == 0 {
		return jf.ErrResult("search_query or non-empty provider_ids is required for search.")
	}
	if args.SearchYear != nil && *args.SearchYear <= 0 {
		return jf.ErrResult("search_year must be a positive year, got %d.", *args.SearchYear)
	}
	searchInfo := map[string]any{}
	if args.SearchQuery != "" {
		searchInfo["Name"] = args.SearchQuery
	}
	if args.SearchYear != nil {
		searchInfo["Year"] = *args.SearchYear
	}
	if len(searchPIDs) > 0 {
		searchInfo["ProviderIds"] = searchPIDs
	}
	if args.SearchLanguage != "" {
		searchInfo["MetadataLanguage"] = args.SearchLanguage
	}
	body := map[string]any{
		"SearchInfo": searchInfo,
	}
	if args.ItemID != "" {
		body["ItemId"] = jf.SanitizeID(args.ItemID)
	}
	if args.ProviderName != "" {
		body["SearchProviderName"] = args.ProviderName
		searchInfo["SearchProviderName"] = args.ProviderName
	}
	if args.IncludeDisabledProviders != nil {
		body["IncludeDisabledProviders"] = *args.IncludeDisabledProviders
		searchInfo["IncludeDisabledProviders"] = *args.IncludeDisabledProviders
	}
	endpoint := fmt.Sprintf("/Items/RemoteSearch/%s", matchedType)
	var results []map[string]any
	if err := client.Post(ctx, endpoint, nil, body, &results); err != nil {
		var apiErr *jf.APIError
		if args.ItemID != "" && errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusNotFound) {
			return jf.ErrResultWithHint(missingItemIDHint, "Jellyfin API error searching with item_id %q: %v", args.ItemID, err)
		}
		return jf.ErrResult("Jellyfin API error: %v", err)
	}
	items := make([]map[string]any, 0, len(results))
	for _, r := range results {
		item := map[string]any{
			"name": jf.GetString(r, "Name"),
		}
		if year := jf.GetIntPtr(r, "ProductionYear"); year != nil {
			item["year"] = *year
		}
		if pd := jf.GetString(r, "PremiereDate"); pd != "" {
			item["premiere_date"] = jf.LocalDate(pd)
		}
		if sp := jf.GetString(r, "SearchProviderName"); sp != "" {
			item["search_provider_name"] = sp
		}
		if pids := jf.ToMap(r["ProviderIds"]); len(pids) > 0 {
			item["provider_ids"] = pids
		}
		if aa := jf.ToMap(r["AlbumArtist"]); aa != nil {
			if aan := jf.GetString(aa, "Name"); aan != "" {
				item["album_artist"] = aan
			}
		} else if aan := jf.GetString(r, "AlbumArtist"); aan != "" {
			item["album_artist"] = aan
		}
		if artistNames := extractObjectNames(r["Artists"]); len(artistNames) > 0 {
			item["artists"] = artistNames
		}
		if imgURL := jf.GetString(r, "ImageUrl"); imgURL != "" {
			item["image_url"] = imgURL
		}
		if ov := jf.GetString(r, "Overview"); ov != "" {
			item["overview"] = jf.Truncate(ov, jf.OverviewMaxLen)
		}
		items = append(items, item)
	}
	if len(items) == 0 {
		if args.ProviderName != "" {
			return jf.TextResult(fmt.Sprintf("Found 0 metadata results for search_type=%s, provider_name=%q. That provider plugin may not be installed or enabled for %s on this server; omit provider_name or set include_disabled_providers=true to query other providers.\n\n[]", matchedType, args.ProviderName, matchedType))
		}
		return jf.TextResult(fmt.Sprintf("Found 0 metadata results for search_type=%s (try omitting search_year, checking original-language spelling, or setting include_disabled_providers=true).\n\n[]", matchedType))
	}
	return jf.TextResult(fmt.Sprintf("Found %d metadata results:\n\n%s", len(items), jf.FormatJSON(items)))
}

func handleMetadataApply(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.MetadataInput) *mcp.CallToolResult {
	if res := jf.DestructiveDisabledError(ctx); res != nil {
		return res
	}
	providerMap := make(map[string]string)
	for k, v := range args.ProviderIDs {
		ck := providerIDKey(k)
		tv := strings.TrimSpace(v)
		if ck != "" && tv != "" {
			providerMap[ck] = tv
		}
	}
	providerKey := providerIDKey(args.ProviderName)
	providerID := strings.TrimSpace(args.ProviderID)
	if providerKey != "" && providerID != "" {
		providerMap[providerKey] = providerID
	}
	if args.ItemID == "" || len(providerMap) == 0 {
		return jf.ErrResult("item_id and either provider_name+provider_id or non-empty provider_ids are required. Use 'search' first to find provider IDs.")
	}
	if args.Year != nil && *args.Year <= 0 {
		return jf.ErrResult("production_year must be a positive year, got %d.", *args.Year)
	}
	body := map[string]any{
		"ProviderIds": providerMap,
	}
	if seedName := strings.TrimSpace(args.Name); seedName != "" {
		body["Name"] = seedName
	}
	if args.Year != nil {
		body["ProductionYear"] = *args.Year
	}
	replaceImages := args.ReplaceAllImages == nil || *args.ReplaceAllImages
	params := url.Values{"ReplaceAllImages": {strconv.FormatBool(replaceImages)}}

	var extInfos []map[string]any
	if err := client.Get(ctx, fmt.Sprintf("/Items/%s/ExternalIdInfos", jf.SanitizeID(args.ItemID)), nil, &extInfos); err == nil && len(extInfos) > 0 {
		validKeys := make([]string, 0, len(extInfos))
		for _, ei := range extInfos {
			if k := strings.TrimSpace(jf.GetString(ei, "Key")); k != "" {
				validKeys = append(validKeys, k)
			}
		}
		if len(validKeys) > 0 {
			for k := range providerMap {
				if !slices.ContainsFunc(validKeys, func(vk string) bool { return strings.EqualFold(vk, k) }) {
					return jf.ErrResult("Provider key %q is not supported for item '%s' (supported external_ids keys: %s).", k, args.ItemID, strings.Join(validKeys, ", "))
				}
			}
		}
	}

	providerSummary := formatProviderIDChange(providerMap)
	if len(providerMap) == 1 && providerKey != "" && providerID != "" {
		providerSummary = fmt.Sprintf("%s ID '%s'", providerKey, providerID)
	}
	var applyWarning string
	if jf.ConfirmationNeededIn(ctx, req, args.Confirm) {
		name, errRes := requireItemName(ctx, client, args.ItemID, "")
		if errRes != nil {
			return errRes
		}
		if replaceImages {
			applyWarning = fmt.Sprintf("Identify '%s' using %s? Its provider IDs, metadata, and existing images/posters are replaced with the provider match (pass replace_all_images=false to keep custom artwork; Jellyfin stores no snapshot to undo).", name, providerSummary)
		} else {
			applyWarning = fmt.Sprintf("Identify '%s' using %s with replace_all_images=false? Its provider IDs and unlocked metadata are replaced with the provider match while existing images/posters are kept (Jellyfin stores no metadata snapshot to undo).", name, providerSummary)
		}
	}
	if result := jf.DestructiveGate(ctx, req, args.Confirm, applyWarning); result != nil {
		return result
	}
	endpoint := fmt.Sprintf("/Items/RemoteSearch/Apply/%s", jf.SanitizeID(args.ItemID))
	if err := client.PostNoContent(ctx, endpoint, params, body); err != nil {
		return apiWriteErr("Failed to apply metadata", err, "Check the item with editor_info (or jellyfin_get_item if find-media is enabled) before retrying.")
	}
	if replaceImages {
		return jf.TextResult("Metadata applied (replace_all_images=true). Provider metadata and artwork replace the item's existing values as the refresh runs.")
	}
	return jf.TextResult("Metadata applied (replace_all_images=false). Provider metadata replaces unlocked fields while existing images are preserved.")
}

func handleMetadataContentType(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.MetadataInput) *mcp.CallToolResult {
	if res := jf.DestructiveDisabledError(ctx); res != nil {
		return res
	}
	ct := strings.TrimSpace(args.ContentType)
	if args.ItemID == "" || ct == "" {
		return jf.ErrResult("item_id and content_type are required for content_type (call editor_info first to inspect content_type_options).")
	}
	var info map[string]any
	if err := client.Get(ctx, fmt.Sprintf("/Items/%s/MetadataEditor", jf.SanitizeID(args.ItemID)), nil, &info); err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) {
			if apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusNotFound {
				return jf.ErrResultWithHint(missingItemIDHint, "Item %q was not found: %v", args.ItemID, err)
			}
			if apiErr.StatusCode == http.StatusForbidden {
				return jf.ErrResult("Jellyfin API error: %v (content_type requires an administrator or elevated Jellyfin user).", err)
			}
		}
		return jf.ErrResult("Jellyfin API error: %v", err)
	}
	currentCT := "unset"
	if info != nil {
		if existing := strings.TrimSpace(jf.GetString(info, "ContentType")); existing != "" {
			currentCT = fmt.Sprintf("%q", existing)
		}
		if rawOpts, hasOpts := info["ContentTypeOptions"]; hasOpts {
			opts := projectNameValuePairs(jf.ToSlice(rawOpts))
			if len(opts) == 0 {
				return jf.ErrResult("Item '%s' has empty content_type_options in Jellyfin; content_type overrides apply only to folders that expose ContentTypeOptions.", args.ItemID)
			}
			matched := ""
			validVals := make([]string, 0, len(opts))
			for _, o := range opts {
				val := o["value"]
				if val == "" {
					val = o["name"]
				}
				validVals = append(validVals, val)
				if strings.EqualFold(ct, val) || strings.EqualFold(ct, o["name"]) {
					matched = val
				}
			}
			if matched == "" {
				return jf.ErrResult("content_type %q is not valid for item '%s' (valid content_type_options: %s).", args.ContentType, args.ItemID, strings.Join(validVals, ", "))
			}
			ct = matched
		}
	}
	itemLabel := args.ItemID
	if name, errRes := requireItemName(ctx, client, args.ItemID, ""); errRes == nil && name != "" {
		itemLabel = name
	}
	warning := fmt.Sprintf("Set content_type override on '%s' to %q (was %s)? Jellyfin reinterprets how items inside this folder are scanned.", itemLabel, ct, currentCT)
	if result := jf.DestructiveGate(ctx, req, args.Confirm, warning); result != nil {
		return result
	}
	if err := client.PostNoContent(ctx, fmt.Sprintf("/Items/%s/ContentType", jf.SanitizeID(args.ItemID)), url.Values{"contentType": {ct}}, nil); err != nil {
		return jf.WriteErrResult("Failed to set content_type", err, "Check editor_info before retrying.")
	}
	return jf.TextResult(fmt.Sprintf("Set content_type override on '%s' to %q (was %s).", itemLabel, ct, currentCT))
}

func handleMetadataUpdate(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.MetadataInput) *mcp.CallToolResult {
	dryRun := args.DryRun != nil && *args.DryRun
	if !dryRun {
		if res := jf.DestructiveDisabledError(ctx); res != nil {
			return res
		}
	}
	if args.ItemID == "" {
		return jf.ErrResult("item_id is required for update.")
	}
	extra, errRes := validateMetadataEditFields(&args)
	if errRes != nil {
		return errRes
	}
	fields := metadataChangeSummary(args, extra)
	if len(fields) == 0 {
		return jf.ErrResult("No fields to update. Provide at least one editable metadata field (such as name, original_title, overview, tagline, genres, tags, studios, people, artists, album_artists, production_year, premiere_date, end_date, community_rating, critic_rating, official_rating, custom_rating, sort_name, display_order, index_number, parent_index_number, airs_before_*, video_3d_format, preferred_metadata_language, lock_data, locked_fields, or provider_ids; pass [] to clear a list field).")
	}
	if dryRun && args.Confirm != nil && *args.Confirm {
		return jf.ErrResult("confirm=true cannot be combined with dry_run=true; pass dry_run=false without confirm first to get the confirmation preview, then confirm after the user approves.")
	}
	userID, err := client.GetUserID(ctx)
	if err != nil {
		return apiErr("resolve connected user", err)
	}
	listNote := metadataListReplacementNote(args, extra)
	if dryRun {
		current, name, errRes := fetchMetadataTargetItem(ctx, client, args.ItemID, userID)
		if errRes != nil {
			return errRes
		}
		diffFields := formatMetadataFieldDiffs(current, args, extra)
		footer := "To apply, call again with dry_run=false and confirm unset to request confirmation (never set confirm=true before CONFIRMATION REQUIRED)."
		if jf.DestructiveDisabledError(ctx) != nil {
			footer = "Note: metadata writes are refused on this connection (--disable-destructive)."
		}
		return jf.TextResult(fmt.Sprintf("Dry run, no changes made. An update of '%s' writes: %s.%s\n\n%s", name, strings.Join(diffFields, ", "), listNote, footer))
	}
	var current map[string]any
	var updateWarning string
	if jf.ConfirmationNeededIn(ctx, req, args.Confirm) {
		var name string
		var errRes *mcp.CallToolResult
		current, name, errRes = fetchMetadataTargetItem(ctx, client, args.ItemID, userID)
		if errRes != nil {
			return errRes
		}
		diffFields := formatMetadataFieldDiffs(current, args, extra)
		updateWarning = fmt.Sprintf("Update metadata of '%s'? Changes: %s.%s", name, strings.Join(diffFields, ", "), listNote)
	}
	if result := jf.DestructiveGate(ctx, req, args.Confirm, updateWarning); result != nil {
		return result
	}

	jf.ReportProgress(ctx, req, 0, 2, "Fetching current item data...")

	if current == nil {
		if err := client.Get(ctx, fmt.Sprintf("/Items/%s", jf.SanitizeID(args.ItemID)), url.Values{"UserId": {userID}}, &current); err != nil {
			return apiErr("get item", err)
		}
		if current == nil {
			current = map[string]any{}
		}
	}

	jf.ReportProgress(ctx, req, 1, 2, "Applying updates...")

	origName := jf.GetString(current, "Name")
	diffSummary := formatMetadataFieldDiffs(current, args, extra)
	jf.ApplyMetadataFields(current, args, extra)
	endpoint := fmt.Sprintf("/Items/%s", jf.SanitizeID(args.ItemID))
	if err := client.PostNoContent(ctx, endpoint, nil, current); err != nil {
		return apiWriteErr("Failed to update item", err, "Check the item with editor_info (or jellyfin_get_item if find-media is enabled) before retrying.")
	}
	jf.ReportProgress(ctx, req, 2, 2, "Metadata update complete")
	if origName != "" && len(diffSummary) > 0 {
		return jf.TextResult(fmt.Sprintf("Item metadata updated on '%s': %s.", origName, strings.Join(diffSummary, ", ")))
	}
	return jf.TextResult("Item metadata updated.")
}

func handleMetadataBatchUpdate(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.MetadataInput) *mcp.CallToolResult {
	dryRun := args.DryRun == nil || *args.DryRun
	if !dryRun {
		if res := jf.DestructiveDisabledError(ctx); res != nil {
			return res
		}
	}
	args.ItemIDs = deduplicateIDs(jf.SplitIDs(args.ItemIDs))
	if len(args.ItemIDs) == 0 {
		return jf.ErrResult("item_ids is required for batch_update (max 50).")
	}
	if len(args.ItemIDs) > jf.MaxBatchItems {
		return jf.ErrResult("batch_update supports at most %d items at a time.", jf.MaxBatchItems)
	}
	extra, errRes := validateMetadataEditFields(&args)
	if errRes != nil {
		return errRes
	}
	fields := metadataChangeSummary(args, extra)
	if len(fields) == 0 {
		return jf.ErrResult("No fields to update. Provide at least one editable metadata field (such as name, overview, genres, tags, studios, production_year, community_rating, official_rating, sort_name, display_order, lock_data, locked_fields, or provider_ids; pass [] to clear a list field).")
	}
	if dryRun && args.Confirm != nil && *args.Confirm {
		if args.DryRun == nil {
			return jf.ErrResult("dry_run defaults to true for 'batch_update'. Pass dry_run=false without confirm first to get the confirmation preview, then confirm after the user approves.")
		}
		return jf.ErrResult("confirm=true cannot be combined with dry_run=true; pass dry_run=false without confirm first to get the confirmation preview, then confirm after the user approves.")
	}
	userID, err := client.GetUserID(ctx)
	if err != nil {
		return apiErr("resolve connected user", err)
	}
	listNote := metadataListReplacementNote(args, extra)
	if dryRun {
		names, byID, errRes := fetchBatchMetadataPreview(ctx, client, args.ItemIDs, userID)
		if errRes != nil {
			return errRes
		}
		targetNames := allNameList(args.ItemIDs, names)
		var perItemLines []string
		for _, id := range args.ItemIDs {
			norm := jf.NormalizeID(id)
			if cur := byID[norm]; len(cur) > 0 {
				label := names[norm]
				if label == "" {
					label = id
				}
				perItemLines = append(perItemLines, fmt.Sprintf("- '%s': %s", label, strings.Join(formatMetadataFieldDiffs(cur, args, extra), ", ")))
			}
		}
		perItemBlock := ""
		if len(perItemLines) > 0 {
			perItemBlock = "\nPer-item preview:\n" + strings.Join(perItemLines, "\n")
		}
		footer := "To apply, call again with dry_run=false and confirm unset to request confirmation (never set confirm=true before CONFIRMATION REQUIRED)."
		if jf.DestructiveDisabledError(ctx) != nil {
			footer = "Note: metadata writes are refused on this connection (--disable-destructive)."
		}
		return jf.TextResult(fmt.Sprintf("Dry run, no changes made. An update of %d %s (%s) writes: %s.%s%s\n\n%s", len(args.ItemIDs), plural(len(args.ItemIDs), "item", "items"), targetNames, strings.Join(fields, ", "), listNote, perItemBlock, footer))
	}

	var preNames map[string]string
	var batchWarning string
	if jf.ConfirmationNeededIn(ctx, req, args.Confirm) {
		var byID map[string]map[string]any
		var errRes *mcp.CallToolResult
		preNames, byID, errRes = fetchBatchMetadataPreview(ctx, client, args.ItemIDs, userID)
		if errRes != nil {
			return errRes
		}
		targetNames := allNameList(args.ItemIDs, preNames)
		var perItemDiffs []string
		for _, id := range args.ItemIDs {
			norm := jf.NormalizeID(id)
			if cur := byID[norm]; len(cur) > 0 {
				label := preNames[norm]
				if label == "" {
					label = id
				}
				perItemDiffs = append(perItemDiffs, fmt.Sprintf("'%s' (%s)", label, strings.Join(formatMetadataFieldDiffs(cur, args, extra), ", ")))
			}
		}
		diffClause := strings.Join(fields, ", ")
		if len(perItemDiffs) > 0 && len(perItemDiffs) <= 10 {
			diffClause = fmt.Sprintf("%s [per item: %s]", strings.Join(fields, ", "), strings.Join(perItemDiffs, "; "))
		}
		batchWarning = fmt.Sprintf("Update metadata of %d %s (%s)? Changes: %s.%s", len(args.ItemIDs), plural(len(args.ItemIDs), "item", "items"), targetNames, diffClause, listNote)
	}
	if result := jf.DestructiveGate(ctx, req, args.Confirm, batchWarning); result != nil {
		return result
	}

	total := float64(len(args.ItemIDs))
	successes := 0
	failures := 0
	unknownWrites := 0
	updatedIDs := make([]string, 0, len(args.ItemIDs))
	updatedNames := make(map[string]string, len(args.ItemIDs))
	var failedItems []map[string]any
	for i, id := range args.ItemIDs {
		if err := ctx.Err(); err != nil {
			remaining := len(args.ItemIDs) - i
			failures += remaining
			entry := map[string]any{
				"item_id": id,
				"stage":   "canceled",
				"error":   fmt.Sprintf("context canceled before remaining %d %s: %v", remaining, plural(remaining, "item", "items"), err),
			}
			if name := preNames[jf.NormalizeID(id)]; name != "" {
				entry["name"] = name
			}
			failedItems = append(failedItems, entry)
			break
		}
		jf.ReportProgress(ctx, req, float64(i), total, fmt.Sprintf("Updating item %d/%d", i+1, int(total)))
		var current map[string]any
		if err := client.Get(ctx, fmt.Sprintf("/Items/%s", jf.SanitizeID(id)), url.Values{"UserId": {userID}}, &current); err != nil {
			failures++
			entry := map[string]any{
				"item_id": id,
				"stage":   "read",
				"error":   summarizeJellyfinError(err),
			}
			if name := preNames[jf.NormalizeID(id)]; name != "" {
				entry["name"] = name
			}
			failedItems = append(failedItems, entry)
			continue
		}
		origName := jf.GetString(current, "Name")
		if origName == "" {
			origName = preNames[jf.NormalizeID(id)]
		}
		jf.ApplyMetadataFields(current, args, extra)
		if err := client.PostNoContent(ctx, fmt.Sprintf("/Items/%s", jf.SanitizeID(id)), nil, current); err != nil {
			failures++
			entry := map[string]any{
				"item_id": id,
				"stage":   "write",
				"error":   summarizeJellyfinError(err),
			}
			if origName != "" {
				entry["name"] = origName
			}
			if jf.OutcomeUnknown(err) {
				entry["outcome_unknown"] = true
				unknownWrites++
			}
			failedItems = append(failedItems, entry)
			continue
		}
		successes++
		updatedIDs = append(updatedIDs, id)
		if origName != "" {
			updatedNames[jf.NormalizeID(id)] = origName
		}
	}
	if failures > 0 {
		jf.ReportProgress(ctx, req, total, total, "Batch update finished with errors")
		unknownNote := ""
		if unknownWrites > 0 {
			unknownNote = " One or more writes ended with an unknown outcome, and Jellyfin may have applied or may still apply them; check item metadata with editor_info or jellyfin_get_item before retrying."
		}
		groupedFailures := groupBatchUpdateFailures(failedItems)
		return jf.ErrResult("Batch update failed on %d of %d %s (updated %d of %d; changes requested: %s).%s\n\n%s", failures, len(args.ItemIDs), plural(len(args.ItemIDs), "item", "items"), successes, len(args.ItemIDs), strings.Join(fields, ", "), unknownNote, jf.FormatJSON(groupedFailures))
	}
	jf.ReportProgress(ctx, req, total, total, "Batch update complete")
	return jf.TextResult(fmt.Sprintf("Batch update complete. Updated %d of %d %s (%s): %s. 0 failures.", successes, len(args.ItemIDs), plural(len(args.ItemIDs), "item", "items"), allNameList(updatedIDs, updatedNames), strings.Join(fields, ", ")))
}

func handleMetadataEditorInfo(ctx context.Context, client jf.Client, args jf.MetadataInput) *mcp.CallToolResult {
	if args.ItemID == "" {
		return jf.ErrResult("item_id is required.")
	}
	var info map[string]any
	endpoint := fmt.Sprintf("/Items/%s/MetadataEditor", jf.SanitizeID(args.ItemID))
	if err := client.Get(ctx, endpoint, nil, &info); err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) {
			if apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusNotFound {
				return jf.ErrResultWithHint(missingItemIDHint, "Item %q was not found: %v", args.ItemID, err)
			}
			if apiErr.StatusCode == http.StatusForbidden {
				return jf.ErrResult("Jellyfin API error: %v (editor_info requires an administrator or elevated Jellyfin user).", err)
			}
		}
		return jf.ErrResult("Jellyfin API error: %v", err)
	}
	ctOpts := projectNameValuePairs(jf.ToSlice(info["ContentTypeOptions"]))
	ratingOpts := projectNameValuePairs(jf.ToSlice(info["ParentalRatingOptions"]))
	rawExt := make([]map[string]any, 0)
	for _, r := range jf.ToSlice(info["ExternalIdInfos"]) {
		if m := jf.ToMap(r); m != nil {
			rawExt = append(rawExt, m)
		}
	}
	projected := map[string]any{
		"content_type":            jf.GetString(info, "ContentType"),
		"content_type_options":    ctOpts,
		"parental_rating_options": ratingOpts,
		"external_id_infos":       projectExternalIDInfos(rawExt),
		"countries_count":         len(jf.ToSlice(info["Countries"])),
		"cultures_count":          len(jf.ToSlice(info["Cultures"])),
	}
	if len(ctOpts) == 0 {
		projected["content_type_note"] = "content_type_options is empty, so Jellyfin does not support overriding content_type on this item."
	}
	userID, _ := client.GetUserID(ctx)
	itemParams := url.Values{}
	if userID != "" {
		itemParams.Set("UserId", userID)
	}
	var curItem map[string]any
	if err := client.Get(ctx, fmt.Sprintf("/Items/%s", jf.SanitizeID(args.ItemID)), itemParams, &curItem); err == nil && len(curItem) > 0 {
		lockedFields := jf.ToStringSlice(curItem["LockedFields"])
		if lockedFields == nil {
			lockedFields = []string{}
		}
		genres := jf.ToStringSlice(curItem["Genres"])
		if genres == nil {
			genres = []string{}
		}
		tags := jf.ToStringSlice(curItem["Tags"])
		if tags == nil {
			tags = []string{}
		}
		curPIDs := make(map[string]string)
		for k, v := range jf.ToMap(curItem["ProviderIds"]) {
			if s, ok := v.(string); ok && s != "" {
				curPIDs[k] = s
			}
		}
		curSummary := map[string]any{
			"id":            args.ItemID,
			"name":          jf.GetString(curItem, "Name"),
			"type":          jf.GetString(curItem, "Type"),
			"lock_data":     jf.GetBool(curItem, "LockData"),
			"locked_fields": lockedFields,
			"genres":        genres,
			"tags":          tags,
			"studios":       extractObjectNames(curItem["Studios"]),
			"provider_ids":  curPIDs,
		}
		if yr := jf.GetIntPtr(curItem, "ProductionYear"); yr != nil {
			curSummary["production_year"] = *yr
		}
		if do := jf.GetString(curItem, "DisplayOrder"); do != "" {
			curSummary["display_order"] = do
		}
		if or := jf.GetString(curItem, "OfficialRating"); or != "" {
			curSummary["official_rating"] = or
		}
		if _, ok := curItem["CommunityRating"]; ok && curItem["CommunityRating"] != nil {
			curSummary["community_rating"] = jf.GetFloat(curItem, "CommunityRating")
		}
		if _, ok := curItem["CriticRating"]; ok && curItem["CriticRating"] != nil {
			curSummary["critic_rating"] = jf.GetFloat(curItem, "CriticRating")
		}
		projected["current_item"] = curSummary
	}
	return jf.TextResult(fmt.Sprintf("Metadata editor options and current item state for %s (static ISO country/culture lists omitted for brevity):\n\n%s", args.ItemID, jf.FormatJSON(projected)))
}

func handleMetadataExternalIDs(ctx context.Context, client jf.Client, args jf.MetadataInput) *mcp.CallToolResult {
	if args.ItemID == "" {
		return jf.ErrResult("item_id is required.")
	}
	var rawIDs []map[string]any
	endpoint := fmt.Sprintf("/Items/%s/ExternalIdInfos", jf.SanitizeID(args.ItemID))
	if err := client.Get(ctx, endpoint, nil, &rawIDs); err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) {
			if apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusNotFound {
				return jf.ErrResultWithHint(missingItemIDHint, "Item %q was not found: %v", args.ItemID, err)
			}
			if apiErr.StatusCode == http.StatusForbidden {
				return jf.ErrResult("Jellyfin API error: %v (external_ids requires an administrator or elevated Jellyfin user).", err)
			}
		}
		return jf.ErrResult("Jellyfin API error: %v", err)
	}
	providers := projectExternalIDInfos(rawIDs)
	return jf.TextResult(fmt.Sprintf("Supported external metadata provider types that item %s can be linked to (%d; these are supported provider types and keys, not external IDs currently stored on the item; rows sharing a name differ by key/type, so report every row with its key and type):\n\n%s", args.ItemID, len(providers), jf.FormatJSON(providers)))
}

func handleMetadataAdditionalParts(ctx context.Context, client jf.Client, args jf.MetadataInput) *mcp.CallToolResult {
	if args.ItemID == "" {
		return jf.ErrResultWithHint(missingItemIDHint, "item_id is required for additional_parts.")
	}
	userID, _ := client.GetUserID(ctx)
	params := url.Values{"Fields": {"Path,MediaStreams"}}
	if userID != "" {
		params.Set("UserId", userID)
	}
	var result map[string]any
	if err := client.Get(ctx, fmt.Sprintf("/Videos/%s/AdditionalParts", jf.SanitizeID(args.ItemID)), params, &result); err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusNotFound) {
			return jf.ErrResultWithHint(missingItemIDHint, "Item %q was not found: %v", args.ItemID, err)
		}
		return jf.ErrResult("Jellyfin API error: %v", err)
	}
	rawParts := jf.ToSlice(result["Items"])
	parts := make([]map[string]any, 0, len(rawParts))
	for _, raw := range rawParts {
		m := jf.ToMap(raw)
		if m == nil {
			continue
		}
		entry := map[string]any{
			"id":   jf.GetString(m, "Id"),
			"name": jf.GetString(m, "Name"),
			"type": jf.GetString(m, "Type"),
		}
		if p := jf.GetString(m, "Path"); p != "" {
			entry["path"] = p
		}
		if idx := jf.GetIntPtr(m, "IndexNumber"); idx != nil {
			entry["index_number"] = *idx
		}
		if ticks := jf.GetInt64(m, "RunTimeTicks"); ticks > 0 {
			entry["runtime_minutes"] = ticks / 600_000_000
		}
		parts = append(parts, entry)
	}
	payload := map[string]any{
		"item_id":    args.ItemID,
		"part_count": len(parts),
		"parts":      parts,
		"note":       "Jellyfin links sequential continuation parts automatically from multi-part filenames (such as -pt1/-pt2 or -cd1/-cd2) in the same folder; Jellyfin has no API to manually link sequential parts, and merge_versions is only for alternate editions/resolutions of the same complete video.",
	}
	return jf.TextResult(fmt.Sprintf("Additional sequential video parts for item %s (%d):\n\n%s", args.ItemID, len(parts), jf.FormatJSON(payload)))
}

func handleMetadataMergeVersions(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.MetadataInput) *mcp.CallToolResult {
	ids := deduplicateIDs(jf.SplitIDs(args.ItemIDs))
	if len(ids) < 2 {
		return jf.ErrResult("item_ids must contain at least 2 distinct item IDs to merge.")
	}
	if len(ids) > jf.MaxBatchItems {
		return jf.ErrResult("Too many items in one merge_versions call (%d given; maximum %d per batch).", len(ids), jf.MaxBatchItems)
	}
	if res := jf.DestructiveDisabledError(ctx); res != nil {
		return res
	}
	warning, preErr := inspectMergeVersions(ctx, client, ids)
	if preErr != nil {
		return preErr
	}
	if result := jf.DestructiveGate(ctx, req, args.Confirm, warning); result != nil {
		return result
	}
	params := url.Values{"ids": {jf.JoinIDs(ids)}}
	if err := client.PostNoContent(ctx, "/Videos/MergeVersions", params, nil); err != nil {
		return apiWriteErr("Failed to merge versions", err, "Check the items with editor_info (or jellyfin_get_item if find-media is enabled) before retrying.")
	}
	return jf.TextResult(formatMergeVersionsResult(ctx, client, ids))
}

func handleMetadataSplitVersions(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.MetadataInput) *mcp.CallToolResult {
	if args.ItemID == "" {
		return jf.ErrResultWithHint("Pass the merged 32-character hex item ID (use jellyfin_search if find-media is enabled).", "item_id is required for split_versions.")
	}
	if res := jf.DestructiveDisabledError(ctx); res != nil {
		return res
	}
	splitInfo, preErr := inspectSplitVersions(ctx, client, args.ItemID)
	if preErr != nil {
		return preErr
	}
	if result := jf.DestructiveGate(ctx, req, args.Confirm, splitInfo.warning); result != nil {
		return result
	}
	endpoint := fmt.Sprintf("/Videos/%s/AlternateSources", jf.SanitizeID(args.ItemID))
	if err := client.Del(ctx, endpoint, nil); err != nil {
		return apiWriteErr("Failed to split versions", err, "Check the item with editor_info (or jellyfin_get_item if find-media is enabled) before retrying.")
	}
	if len(splitInfo.sourceIDs) > 0 {
		return jf.TextResult(fmt.Sprintf("Split %d alternate versions of '%s' into separate items (item_ids: %s).", len(splitInfo.sourceIDs), splitInfo.name, strings.Join(splitInfo.sourceIDs, ", ")))
	}
	return jf.TextResult("Alternate versions split into separate items.")
}

// inspectMergeVersions validates requested item IDs and builds the
// merge_versions confirmation prompt with item names, years, and resolutions.
func inspectMergeVersions(ctx context.Context, client jf.Client, ids []string) (string, *mcp.CallToolResult) {
	labels := make(map[string]string, len(ids))
	userID, _ := client.GetUserID(ctx)
	params := url.Values{"Ids": {jf.JoinIDs(ids)}, "Fields": {"MediaStreams"}}
	if userID != "" {
		params.Set("UserId", userID)
	}
	var out struct {
		Items []map[string]any `json:"Items"`
	}
	distinctTitles := make(map[string]bool, len(ids))
	distinctYears := make(map[int]bool, len(ids))
	if err := client.Get(ctx, "/Items", params, &out); err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusNotFound) {
			return "", jf.ErrResultWithHint(missingItemIDHint, "Invalid item_ids: %v", err)
		}
		return "", jf.ErrResult("Jellyfin API error checking item_ids: %v", err)
	} else if out.Items != nil {
		found := make(map[string]bool, len(out.Items))
		itemTypes := make(map[string]string, len(out.Items))
		rawNames := make(map[string]string, len(out.Items))
		for _, it := range out.Items {
			id := jf.NormalizeID(jf.GetString(it, "Id"))
			found[id] = true
			typ := jf.GetString(it, "Type")
			itemTypes[id] = typ
			name := jf.GetString(it, "Name")
			rawNames[id] = name
			if name != "" {
				distinctTitles[strings.ToLower(strings.TrimSpace(name))] = true
			}
			year := jf.GetInt(it, "ProductionYear")
			if year > 0 {
				distinctYears[year] = true
			}
			if name == "" {
				continue
			}
			label := name
			if year > 0 {
				label = fmt.Sprintf("%s (%d)", label, year)
			}
			if res := videoStreamLabel(jf.ToSlice(it["MediaStreams"])); res != "" {
				label = fmt.Sprintf("%s [%s]", label, res)
			}
			labels[id] = label
		}
		labelCounts := make(map[string]int, len(labels))
		for _, lbl := range labels {
			labelCounts[lbl]++
		}
		for id, lbl := range labels {
			if labelCounts[lbl] > 1 {
				labels[id] = fmt.Sprintf("%s (id=%s)", lbl, id)
			}
		}
		for _, rawID := range ids {
			norm := jf.NormalizeID(rawID)
			if !found[norm] {
				return "", jf.ErrResultWithHint(missingItemIDHint, "Item %q was not found.", rawID)
			}
			if typ := itemTypes[norm]; typ != "" && !isVideoItemType(typ) {
				art := indefiniteArticle(typ)
				if n := rawNames[norm]; n != "" {
					return "", jf.ErrResult("Item '%s' (%s) is %s %s item, not a video item. merge_versions applies only to alternate editions of a video item (use jellyfin_collections for multi-item BoxSets).", n, rawID, art, typ)
				}
				return "", jf.ErrResult("Item %q is %s %s item, not a video item. merge_versions applies only to alternate editions of a video item.", rawID, art, typ)
			}
		}
	}
	mismatchNote := ""
	if len(distinctTitles) > 1 || len(distinctYears) > 1 {
		mismatchNote = " Note: these items have different titles or release years; merge_versions is only for alternate files/resolutions of the same movie or episode (use jellyfin_collections for multi-film BoxSets)."
	}
	return fmt.Sprintf("Merge %s into alternate versions of one item? Jellyfin combines them under a single library entry (preferring a non-3D, highest-resolution version as primary).%s", allNameList(ids, labels), mismatchNote), nil
}

func formatMergeVersionsResult(ctx context.Context, client jf.Client, ids []string) string {
	userID, _ := client.GetUserID(ctx)
	params := url.Values{"Ids": {jf.JoinIDs(ids)}, "Fields": {"MediaSources,MediaStreams,Path"}}
	if userID != "" {
		params.Set("UserId", userID)
	}
	var out struct {
		Items []map[string]any `json:"Items"`
	}
	if err := client.Get(ctx, "/Items", params, &out); err != nil || len(out.Items) == 0 {
		return fmt.Sprintf("Merged %d items as alternate versions.", len(ids))
	}
	var primary map[string]any
	bestSources := 0
	for _, it := range out.Items {
		ms := jf.ToSlice(it["MediaSources"])
		if hasGroupedAlternateSource(it) || len(ms) > bestSources {
			bestSources = len(ms)
			primary = it
			if hasGroupedAlternateSource(it) {
				break
			}
		}
	}
	if primary == nil {
		primary = out.Items[0]
	}
	primaryID := jf.GetString(primary, "Id")
	primaryName := jf.GetString(primary, "Name")
	rawSources := jf.ToSlice(primary["MediaSources"])
	if primaryID == "" || len(rawSources) == 0 {
		return fmt.Sprintf("Merged %d items as alternate versions.", len(ids))
	}
	sources := make([]map[string]any, 0, len(rawSources))
	for _, raw := range rawSources {
		m := jf.ToMap(raw)
		if m == nil {
			continue
		}
		entry := map[string]any{
			"id":   jf.GetString(m, "Id"),
			"name": jf.GetString(m, "Name"),
			"type": jf.GetString(m, "Type"),
		}
		if res := videoStreamLabel(jf.ToSlice(m["MediaStreams"])); res != "" {
			entry["resolution"] = res
		}
		if c := jf.GetString(m, "Container"); c != "" {
			entry["container"] = c
		}
		if p := jf.GetString(m, "Path"); p != "" {
			entry["path"] = p
		}
		sources = append(sources, entry)
	}
	summary := map[string]any{
		"primary_item_id": primaryID,
		"name":            primaryName,
		"merged_count":    len(ids),
		"media_sources":   sources,
	}
	return fmt.Sprintf("Merged %d items into surviving primary item '%s' (primary_item_id: %s) with %d attached media_sources:\n\n%s", len(ids), primaryName, primaryID, len(sources), jf.FormatJSON(summary))
}

func videoStreamLabel(streams []any) string {
	for _, raw := range streams {
		m := jf.ToMap(raw)
		if jf.GetString(m, "Type") != "Video" {
			continue
		}
		if title := jf.GetString(m, "DisplayTitle"); title != "" {
			return title
		}
		w, h := jf.GetInt(m, "Width"), jf.GetInt(m, "Height")
		if w > 0 && h > 0 {
			return fmt.Sprintf("%dx%d", w, h)
		}
	}
	return ""
}

func hasGroupedAlternateSource(item map[string]any) bool {
	for _, raw := range jf.ToSlice(item["MediaSources"]) {
		if m := jf.ToMap(raw); strings.EqualFold(jf.GetString(m, "Type"), "Grouping") {
			return true
		}
	}
	return len(jf.ToSlice(item["LinkedAlternateVersions"])) > 0
}

type splitVersionsInfo struct {
	name      string
	warning   string
	sourceIDs []string
}

func inspectSplitVersions(ctx context.Context, client jf.Client, itemID string) (splitVersionsInfo, *mcp.CallToolResult) {
	name := itemID
	var item map[string]any
	userID, _ := client.GetUserID(ctx)
	params := url.Values{"Fields": {"MediaSources"}}
	if userID != "" {
		params.Set("UserId", userID)
	}
	if err := client.Get(ctx, "/Items/"+jf.SanitizeID(itemID), params, &item); err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) {
			if apiErr.StatusCode == http.StatusBadRequest {
				return splitVersionsInfo{}, jf.ErrResultWithHint("Pass the merged 32-character hex item ID (use jellyfin_search if find-media is enabled).", "item_id %q is not a valid Jellyfin item ID.", itemID)
			}
			if apiErr.StatusCode == http.StatusNotFound {
				return splitVersionsInfo{}, jf.ErrResultWithHint("Pass the merged 32-character hex item ID (use jellyfin_search if find-media is enabled).", "Item %q was not found.", itemID)
			}
		}
		return splitVersionsInfo{}, jf.ErrResult("Jellyfin API error checking item %q: %v", itemID, err)
	}
	if n := jf.GetString(item, "Name"); n != "" {
		name = n
	}
	// Jellyfin's BaseItemDto marks manually merged alternate versions with
	// MediaSources[i].Type == "Grouping", whereas folder-grouped files in the
	// same directory all report Type == "Default".
	if item != nil && !hasGroupedAlternateSource(item) {
		if len(jf.ToSlice(item["MediaSources"])) > 1 || jf.GetInt(item, "MediaSourceCount") > 1 {
			return splitVersionsInfo{}, jf.ErrResult("'%s' has folder-grouped versions in the same directory rather than manually merged versions, so split_versions cannot separate them. Move the files into separate folders and scan the library instead.", name)
		}
		if item["MediaSources"] != nil || item["MediaSourceCount"] != nil {
			return splitVersionsInfo{}, jf.ErrResult("'%s' has no merged alternate versions to split.", name)
		}
	}
	var sourceIDs []string
	for _, raw := range jf.ToSlice(item["MediaSources"]) {
		if m := jf.ToMap(raw); m != nil {
			if sid := strings.TrimSpace(jf.GetString(m, "Id")); sid != "" && !slices.Contains(sourceIDs, sid) {
				sourceIDs = append(sourceIDs, sid)
			}
		}
	}
	return splitVersionsInfo{
		name:      name,
		warning:   fmt.Sprintf("Split the alternate versions of '%s' back into separate items?", name),
		sourceIDs: sourceIDs,
	}, nil
}
