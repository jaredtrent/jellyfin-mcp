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

// uploadImageTypes are the media types an uploaded image may have. The
// server takes the saved file's extension from the request's Content-Type,
// and its image encoder decodes each of these.
var uploadImageTypes = []string{"image/jpeg", "image/png", "image/webp", "image/gif", "image/bmp"}

// imageTypes are Jellyfin's ImageType values. image_type is a path segment of
// the image routes, so only these values are sent.
var imageTypes = []string{"Primary", "Art", "Backdrop", "Banner", "Logo", "Thumb", "Disc", "Box", "Screenshot", "Menu", "Chapter", "BoxRear", "Profile"}

var imageRenderFormats = []string{"Bmp", "Gif", "Jpg", "Png", "Webp", "Svg"}

func registerImagesTool(server *mcp.Server, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool) {
	ok, ro, annot := toolMode(enabled, "jellyfin_images", AnnotDestructiveOpenWorld, AnnotReadOnlyOpenWorld)
	if !ok {
		return
	}
	imgActions := MultiActionCatalogs["jellyfin_images"]
	imageTypeEnum := make([]any, len(imageTypes))
	for i, v := range imageTypes {
		imageTypeEnum[i] = v
	}
	formatEnum := []any{"Bmp", "Gif", "Jpg", "Png", "Webp", "Svg"}
	schema := jf.WithEnums[jf.ImagesInput](map[string][]any{
		"action":     imgActions.AllEnum(),
		"image_type": imageTypeEnum,
		"format":     formatEnum,
	})
	for _, field := range []string{"start_index", "image_index", "new_index"} {
		jf.WithPropBounds(schema, field, jf.Ptr(0.0), nil)
	}
	jf.WithPropBounds(schema, "limit", jf.Ptr(1.0), jf.Ptr(float64(jf.MaxLimitCap)))
	desc := fmt.Sprintf("Manage per-item library artwork (excludes server branding and user avatars): list (slots, dimensions, byte sizes, server disk paths, cache tags, BlurHash), get_url (verified permanent URLs with optional max_width, max_height, quality, format, tag; never hand-append query parameters), get_image (bounded ImageContent preview for vision models), remote_providers (enabled providers and image types), remote_list (paged candidates with include_all_languages and thumbnail_url; Logo=clearlogo, Art=clearart), remote_download, upload (<=%d MiB; image_index replaces a Backdrop/Screenshot index in place), reorder, or delete (confirm-gated; delete and occupied slot overwrites refused under --disable-destructive). Overwritten artwork keeps no version history (recoverable only from a user copy or Metadata backup). Video-frame timestamp capture is unsupported.", maxUploadBytes>>20)
	if ro {
		schema = jf.WithEnumsFiltered[jf.ImagesInput](map[string][]any{
			"action":     imgActions.ReadOnlyEnum(),
			"image_type": imageTypeEnum,
			"format":     formatEnum,
		}, []string{"action", "item_id", "image_type", "provider_name", "include_all_languages", "start_index", "limit", "image_index", "max_width", "max_height", "quality", "format", "tag"})
		for _, field := range []string{"start_index", "image_index"} {
			jf.WithPropBounds(schema, field, jf.Ptr(0.0), nil)
		}
		jf.WithPropBounds(schema, "limit", jf.Ptr(1.0), jf.Ptr(float64(jf.MaxLimitCap)))
		desc = "Inspect per-item library artwork (excludes server branding splashscreens and user avatars): list (slots, dimensions, byte sizes, server disk paths, cache tags, and BlurHash), get_url (verified permanent URLs with optional max_width, max_height, quality, format, and tag; blur/fill/overlay params are not exposed here, so never hand-append query parameters), get_image (bounded ImageContent preview for vision-capable models), remote_providers (enabled providers and supported image types), or remote_list (paged provider candidates with include_all_languages and thumbnail_url; use Logo for clearlogo and Art for clearart). Downloading, uploading, reordering, or deleting item artwork requires the manage-media toolset."
	}
	mcp.AddTool(server, &mcp.Tool{
		Name:         "jellyfin_images",
		Title:        "Images",
		InputSchema:  schema,
		OutputSchema: jf.SchemaFor[jf.ImagesOutput](),
		Description:  desc,
		Annotations:  annot,
	}, func(ctx context.Context, req *mcp.CallToolRequest, args jf.ImagesInput) (*mcp.CallToolResult, *jf.ImagesOutput, error) {
		if ro {
			if res := imgActions.RequireReadOnly(args.Action); res != nil {
				return res, nil, nil
			}
		}
		if !imgActions.Has(args.Action) {
			return imgActions.InvalidActionErr(args.Action), nil, nil
		}
		rawItemID := strings.TrimSpace(args.ItemID)
		if rawItemID == "" {
			return jf.ErrResultWithHint(imagesItemIDHint(enabled), "item_id is required for %s.", args.Action), nil, nil
		}
		if strings.ContainsAny(rawItemID, " \t\r\n") {
			return jf.ErrResultWithHint(imagesItemIDHint(enabled), "Invalid item_id %q: item_id must be a Jellyfin item ID, not a title or person name.", rawItemID), nil, nil
		}
		if args.Action == "delete" {
			if res := jf.DestructiveDisabledError(ctx); res != nil {
				return res, nil, nil
			}
		}
		itemID := jf.SanitizeID(rawItemID)
		explicitImageType := strings.TrimSpace(args.ImageType)
		imageType := explicitImageType
		if imageType == "" {
			if args.Action == "reorder" {
				imageType = "Backdrop"
			} else {
				imageType = "Primary"
			}
		}
		if explicitImageType != "" && !slices.Contains(imageTypes, explicitImageType) {
			return jf.ErrResult("image_type %q is not a Jellyfin image type (use 'Logo' for clearlogo or 'Art' for clearart). Valid types: %s.", args.ImageType, strings.Join(imageTypes, ", ")), nil, nil
		}
		if args.Confirm != nil && args.Action != "delete" {
			return jf.ErrResult("confirm is only supported for action='delete', not '%s'.", args.Action), nil, nil
		}

		switch args.Action {
		case "list":
			res, out := handleImagesList(ctx, client, rawItemID, itemID, explicitImageType, enabled)
			return res, out, nil
		case "get_url":
			res, out := handleImagesGetURL(ctx, client, rawItemID, itemID, imageType, args, enabled)
			return res, out, nil
		case "get_image":
			res, out := handleImagesGet(ctx, client, rawItemID, itemID, imageType, args, enabled)
			return res, out, nil
		case "remote_providers":
			res, out := handleImagesRemoteProviders(ctx, client, rawItemID, itemID, enabled)
			return res, out, nil
		case "remote_list":
			res, out := handleImagesRemoteList(ctx, client, rawItemID, itemID, explicitImageType, args, enabled)
			return res, out, nil
		case "remote_download":
			res, out := handleImagesRemoteDownload(ctx, client, rawItemID, itemID, imageType, args, enabled)
			return res, out, nil
		case "upload":
			res, out := handleImagesUpload(ctx, client, rawItemID, itemID, imageType, args, enabled)
			return res, out, nil
		case "reorder":
			res, out := handleImagesSetIndex(ctx, client, rawItemID, itemID, imageType, args, enabled)
			return res, out, nil
		case "delete":
			res, out := handleImagesDelete(ctx, req, client, rawItemID, itemID, imageType, args, enabled)
			return res, out, nil
		default:
			return imgActions.InvalidActionErr(args.Action), nil, nil
		}
	})
}

func handleImagesList(ctx context.Context, client jf.Client, rawItemID, itemID, explicitImageType string, enabled func(string, *mcp.ToolAnnotations) bool) (*mcp.CallToolResult, *jf.ImagesOutput) {
	var images []map[string]any
	endpoint := fmt.Sprintf("/Items/%s/Images", itemID)
	if err := client.Get(ctx, endpoint, nil, &images); err != nil {
		return imagesAPIErr(rawItemID, err, enabled), nil
	}
	items := make([]jf.ImageSlotEntry, 0, len(images))
	summaryParts := make([]string, 0, len(images))
	for _, img := range images {
		tName := jf.GetString(img, "ImageType")
		if explicitImageType != "" && !strings.EqualFold(tName, explicitImageType) {
			continue
		}
		idxPtr := jf.GetIntPtr(img, "ImageIndex")
		slotIdx := 0
		if idxPtr != nil {
			slotIdx = *idxPtr
		}
		wPtr := jf.GetIntPtr(img, "Width")
		hPtr := jf.GetIntPtr(img, "Height")
		entry := jf.ImageSlotEntry{
			Slot:           fmt.Sprintf("%s (index %d)", tName, slotIdx),
			ImageType:      tName,
			SlotIndex:      slotIdx,
			ImageIndex:     idxPtr,
			Width:          wPtr,
			Height:         hPtr,
			ServerFilePath: jf.GetString(img, "Path"),
			ImageTag:       jf.GetString(img, "ImageTag"),
			BlurHash:       jf.GetString(img, "BlurHash"),
		}
		if sz := jf.GetInt64(img, "Size"); sz > 0 {
			entry.Size = sz
			entry.SizeHuman = jf.FormatByteSize(sz)
		}
		summary := fmt.Sprintf("%s[%d]", tName, slotIdx)
		if wPtr != nil && hPtr != nil {
			summary += fmt.Sprintf(" %dx%d", *wPtr, *hPtr)
		}
		if entry.SizeHuman != "" {
			summary += " (" + entry.SizeHuman + ")"
		}
		summaryParts = append(summaryParts, summary)
		items = append(items, entry)
	}
	slotSummary := "none"
	if len(summaryParts) > 0 {
		slotSummary = strings.Join(summaryParts, ", ")
	}
	shown := len(items)
	total := len(images)
	scope := fmt.Sprintf("Images (%d; slots: %s; server_file_path is a disk path on the Jellyfin host, not an HTTP URL, so call action=get_url with image_type and image_index for direct HTTP URLs)", shown, slotSummary)
	if explicitImageType != "" {
		scope = fmt.Sprintf("Images (%d of %d total, filtered by image_type=%s; slots: %s; server_file_path is a disk path on the Jellyfin host, not an HTTP URL, so call action=get_url with image_type and image_index for direct HTTP URLs)", shown, total, explicitImageType, slotSummary)
	}
	return nil, &jf.ImagesOutput{
		Action:           "list",
		ActionScope:      scope,
		ItemID:           rawItemID,
		ImageType:        explicitImageType,
		ReturnedCount:    &shown,
		TotalRecordCount: &total,
		Slots:            &items,
	}
}

func handleImagesGetURL(ctx context.Context, client jf.Client, rawItemID, itemID, imageType string, args jf.ImagesInput, enabled func(string, *mcp.ToolAnnotations) bool) (*mcp.CallToolResult, *jf.ImagesOutput) {
	idx := 0
	if args.ImageIndex != nil {
		idx = *args.ImageIndex
	}
	if idx < 0 {
		return jf.ErrResult("image_index must be 0 or greater (got %d).", idx), nil
	}
	renderParams, canonFmt, errRes := validateImageRenderParams(args, false)
	if errRes != nil {
		return errRes, nil
	}
	var images []map[string]any
	if err := client.Get(ctx, fmt.Sprintf("/Items/%s/Images", itemID), nil, &images); err != nil {
		return imagesAPIErr(rawItemID, err, enabled), nil
	}
	var tag string
	if images != nil {
		matched := matchImageSlot(images, imageType, idx)
		if matched == nil {
			return jf.ErrResult("Item '%s' has no %s image at index %d (present artwork slots: %s).", rawItemID, imageType, idx, summarizeImageSlots(images)), nil
		}
		tag = jf.GetString(matched, "ImageTag")
	}
	if explicitTag := strings.TrimSpace(args.Tag); explicitTag != "" {
		if tag != "" && explicitTag != tag {
			return jf.ErrResult("tag %q does not match this slot's current ImageTag %q; omit tag so get_url populates the verified cache tag automatically.", explicitTag, tag), nil
		}
		tag = explicitTag
	}
	imageURL := buildItemImageURLWithQuery(client.BaseURL(), itemID, imageType, idx, tag, renderParams)
	renderNote := "Permanent, unauthenticated Jellyfin image URL with no expiration; works where this server URL is reachable. Supports max_width, max_height, quality, format, and tag only; blur, fillWidth/fillHeight, and overlay parameters are not exposed by this tool."
	if canonFmt != "" {
		renderNote = fmt.Sprintf("Rendered as %s. ", canonFmt) + renderNote
	}
	return nil, &jf.ImagesOutput{
		Action:    "get_url",
		ItemID:    rawItemID,
		ImageType: imageType,
		SlotIndex: &idx,
		URL:       imageURL,
		Note:      renderNote,
	}
}

func handleImagesGet(ctx context.Context, client jf.Client, rawItemID, itemID, imageType string, args jf.ImagesInput, enabled func(string, *mcp.ToolAnnotations) bool) (*mcp.CallToolResult, *jf.ImagesOutput) {
	idx := 0
	if args.ImageIndex != nil {
		idx = *args.ImageIndex
	}
	if idx < 0 {
		return jf.ErrResult("image_index must be 0 or greater (got %d).", idx), nil
	}
	renderParams, _, errRes := validateImageRenderParams(args, true)
	if errRes != nil {
		return errRes, nil
	}
	var images []map[string]any
	if err := client.Get(ctx, fmt.Sprintf("/Items/%s/Images", itemID), nil, &images); err != nil {
		return imagesAPIErr(rawItemID, err, enabled), nil
	}
	var tag string
	if images != nil {
		matched := matchImageSlot(images, imageType, idx)
		if matched == nil {
			return jf.ErrResult("Item '%s' has no %s image at index %d (present artwork slots: %s).", rawItemID, imageType, idx, summarizeImageSlots(images)), nil
		}
		tag = jf.GetString(matched, "ImageTag")
	}
	if tag != "" && renderParams.Get("tag") == "" {
		renderParams.Set("tag", tag)
	}
	imgEndpoint := fmt.Sprintf("/Items/%s/Images/%s/%d", itemID, imageType, idx)
	imgBytes, err := client.DoRequest(ctx, http.MethodGet, imgEndpoint, renderParams, nil)
	if err != nil {
		return imagesAPIErr(rawItemID, err, enabled), nil
	}
	if len(imgBytes) == 0 {
		return jf.ErrResult("Jellyfin returned an empty image body for item '%s' %s[%d].", rawItemID, imageType, idx), nil
	}
	const maxPreviewBytes = 5 << 20
	if len(imgBytes) > maxPreviewBytes {
		return jf.ErrResult("Rendered image for item '%s' %s[%d] is %d bytes (exceeds %d MiB preview limit); pass a smaller max_width.", rawItemID, imageType, idx, len(imgBytes), maxPreviewBytes>>20), nil
	}
	mimeType := http.DetectContentType(imgBytes[:min(len(imgBytes), 512)])
	if !strings.HasPrefix(mimeType, "image/") {
		mimeType = "image/jpeg"
	}
	imgSize := int64(len(imgBytes))
	summary := fmt.Sprintf("Image preview for item '%s' %s[%d] (%s, %s). IMPORTANT: If you cannot directly perceive the attached MCP ImageContent pixels (text-only model or non-vision client), DO NOT guess or invent any scene, character, or spoiler details; state plainly that visual pixel inspection is unavailable in this text-only session and offer the direct image URL so the user can view the image directly.", rawItemID, imageType, idx, mimeType, jf.FormatByteSize(imgSize))
	return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: summary},
				&mcp.ImageContent{Data: imgBytes, MIMEType: mimeType},
			},
		}, &jf.ImagesOutput{
			Action:    "get_image",
			ItemID:    rawItemID,
			ImageType: imageType,
			SlotIndex: &idx,
			MIME:      mimeType,
			SizeBytes: &imgSize,
			Message:   summary,
		}
}

func handleImagesRemoteProviders(ctx context.Context, client jf.Client, rawItemID, itemID string, enabled func(string, *mcp.ToolAnnotations) bool) (*mcp.CallToolResult, *jf.ImagesOutput) {
	var providers []map[string]any
	endpoint := fmt.Sprintf("/Items/%s/RemoteImages/Providers", itemID)
	if err := client.Get(ctx, endpoint, nil, &providers); err != nil {
		return imagesAPIErr(rawItemID, err, enabled), nil
	}
	out := make([]jf.RemoteImageProviderInfo, 0, len(providers))
	names := make([]string, 0, len(providers))
	for _, p := range providers {
		name := jf.GetString(p, "Name")
		supported := jf.ToStringSlice(p["SupportedImages"])
		if supported == nil {
			supported = []string{}
		}
		if name != "" {
			names = append(names, fmt.Sprintf("%s (%s)", name, strings.Join(supported, ", ")))
		}
		out = append(out, jf.RemoteImageProviderInfo{
			Name:            name,
			SupportedImages: supported,
		})
	}
	summary := "none"
	if len(names) > 0 {
		summary = strings.Join(names, "; ")
	}
	count := len(out)
	return nil, &jf.ImagesOutput{
		Action:          "remote_providers",
		ActionScope:     fmt.Sprintf("Enabled remote image providers for item '%s' (%d: %s)", rawItemID, count, summary),
		ItemID:          rawItemID,
		ReturnedCount:   &count,
		ProviderDetails: &out,
	}
}

func handleImagesRemoteList(ctx context.Context, client jf.Client, rawItemID, itemID, explicitImageType string, args jf.ImagesInput, enabled func(string, *mcp.ToolAnnotations) bool) (*mcp.CallToolResult, *jf.ImagesOutput) {
	if args.StartIndex != nil && *args.StartIndex < 0 {
		return jf.ErrResult("start_index must be 0 or greater (got %d).", *args.StartIndex), nil
	}
	if args.Limit < 0 {
		return jf.ErrResult("limit must be between 1 and %d (got %d).", jf.MaxLimitCap, args.Limit), nil
	}
	params := url.Values{}
	provider := strings.TrimSpace(args.Provider)
	if strings.EqualFold(provider, "fanart.tv") {
		provider = "FanArt"
	} else if strings.EqualFold(provider, "tmdb") || strings.EqualFold(provider, "themoviedb.org") {
		provider = "TheMovieDb"
	} else if strings.EqualFold(provider, "tvdb") || strings.EqualFold(provider, "thetvdb.com") {
		provider = "TheTVDB"
	}
	if provider != "" {
		params.Set("ProviderName", provider)
	}
	typeLabel := "all"
	if explicitImageType != "" {
		params.Set("Type", explicitImageType)
		typeLabel = explicitImageType
	}
	allLangs := args.IncludeAllLanguages != nil && *args.IncludeAllLanguages
	if allLangs {
		params.Set("IncludeAllLanguages", "true")
	}
	startIdx := 0
	if args.StartIndex != nil {
		startIdx = *args.StartIndex
	}
	if startIdx > 0 {
		params.Set("StartIndex", strconv.Itoa(startIdx))
	}
	limit := jf.ClampInt(args.Limit, 25, jf.MaxLimitCap)
	params.Set("Limit", strconv.Itoa(limit))
	endpoint := fmt.Sprintf("/Items/%s/RemoteImages", itemID)
	var result map[string]any
	if err := client.Get(ctx, endpoint, params, &result); err != nil {
		return imagesAPIErr(rawItemID, err, enabled), nil
	}
	providers := jf.ToStringSlice(result["Providers"])
	if providers == nil {
		providers = []string{}
	}
	totalCount := jf.GetInt(result, "TotalRecordCount")
	rawImages := jf.ToSlice(result["Images"])
	if len(rawImages) > limit {
		rawImages = rawImages[:limit]
	}
	items := make([]jf.RemoteImageCandidate, 0, len(rawImages))
	langCounts := make(map[string]int)
	for _, raw := range rawImages {
		m := jf.ToMap(raw)
		if m == nil {
			continue
		}
		lang := jf.GetString(m, "Language")
		if lang == "" {
			langCounts["none/textless"]++
		} else {
			langCounts[lang]++
		}
		cand := jf.RemoteImageCandidate{
			URL:          jf.GetString(m, "Url"),
			ThumbnailURL: jf.GetString(m, "ThumbnailUrl"),
			ProviderName: jf.GetString(m, "ProviderName"),
			Type:         jf.GetString(m, "Type"),
			Width:        jf.GetIntPtr(m, "Width"),
			Height:       jf.GetIntPtr(m, "Height"),
			Language:     lang,
			VoteCount:    jf.GetIntPtr(m, "VoteCount"),
			RatingType:   jf.GetString(m, "RatingType"),
		}
		if _, hasRating := m["CommunityRating"]; hasRating && m["CommunityRating"] != nil {
			r := jf.GetFloat(m, "CommunityRating")
			cand.CommunityRating = &r
		}
		items = append(items, cand)
	}
	langScope := "server language and textless candidates"
	if allLangs {
		langScope = "all languages"
	}
	returnedCount := len(items)
	out := &jf.ImagesOutput{
		Action:              "remote_list",
		ItemID:              rawItemID,
		Type:                typeLabel,
		IncludeAllLanguages: &allLangs,
		LanguageScope:       langScope,
		StartIndex:          &startIdx,
		ReturnedCount:       &returnedCount,
		TotalRecordCount:    &totalCount,
		Providers:           providers,
		Images:              &items,
		ProviderFilter:      provider,
	}
	if len(langCounts) > 0 {
		out.LanguagesInPage = langCounts
	}
	if startIdx+returnedCount < totalCount && returnedCount > 0 {
		nextIdx := startIdx + returnedCount
		out.NextStartIndex = &nextIdx
		out.PagingNote = fmt.Sprintf("Showing %d candidates starting at start_index=%d of %d total; pass start_index=%d and limit=%d for the next page.", returnedCount, startIdx, totalCount, nextIdx, limit)
	}
	out.ActionScope = fmt.Sprintf("Remote images (showing %d from start_index=%d of %d, type=%s, %s, enabled providers: %s)", returnedCount, startIdx, totalCount, typeLabel, langScope, formatProviderList(providers))
	if provider != "" && returnedCount == 0 && len(providers) > 0 && !slices.ContainsFunc(providers, func(p string) bool { return strings.EqualFold(p, provider) }) {
		out.Note = fmt.Sprintf("Provider %q is not among this item's enabled remote image providers (%s). Adding another provider requires installing its plugin and enabling it under the library's image fetchers in the Jellyfin Dashboard.", provider, strings.Join(providers, ", "))
		out.ActionScope = fmt.Sprintf("Remote images (0 of %d, type=%s, provider_name=%q not enabled; enabled providers: %s)", totalCount, typeLabel, provider, formatProviderList(providers))
	}
	return nil, out
}

func handleImagesRemoteDownload(ctx context.Context, client jf.Client, rawItemID, itemID, imageType string, args jf.ImagesInput, enabled func(string, *mcp.ToolAnnotations) bool) (*mcp.CallToolResult, *jf.ImagesOutput) {
	rawURL, errMsg := validateRemoteImageURL(args.ImageURL)
	if errMsg != "" {
		return jf.ErrResult("%s", errMsg), nil
	}
	existingCount, multiSlot, preErr := inspectImageSlotWrite(ctx, client, rawItemID, itemID, imageType, enabled)
	if preErr != nil {
		return preErr, nil
	}
	// The endpoint reads the image type and URL from the query and
	// takes no body.
	params := url.Values{"Type": {imageType}, "ImageUrl": {rawURL}}
	endpoint := fmt.Sprintf("/Items/%s/RemoteImages/Download", itemID)
	if err := client.PostNoContent(ctx, endpoint, params, nil); err != nil {
		return jf.WriteErrResult(fmt.Sprintf("Failed to download image for item '%s'", rawItemID), err, "Check 'list' to see current artwork slots before retrying."), nil
	}
	slotIdx := 0
	if multiSlot {
		slotIdx = existingCount
	}
	return nil, &jf.ImagesOutput{
		Action:    "remote_download",
		ItemID:    rawItemID,
		ImageType: imageType,
		SlotIndex: &slotIdx,
		Message:   formatImageWriteResult("Remote image downloaded", rawItemID, imageType, existingCount, multiSlot),
	}
}

func handleImagesUpload(ctx context.Context, client jf.Client, rawItemID, itemID, imageType string, args jf.ImagesInput, enabled func(string, *mcp.ToolAnnotations) bool) (*mcp.CallToolResult, *jf.ImagesOutput) {
	if args.ImageIndex != nil && *args.ImageIndex < 0 {
		return jf.ErrResult("image_index must be 0 or greater (got %d).", *args.ImageIndex), nil
	}
	if args.ImageData == "" {
		return jf.ErrResult("image_data (a base64-encoded JPEG, PNG, WebP, GIF, or BMP file) is required for upload."), nil
	}
	// Validate base64 and image header before touching Jellyfin, and
	// verify item/slot state via inspectImageUploadSlot before streaming.
	decoded, err := decodeBase64Head(args.ImageData, maxUploadBytes)
	if err != nil {
		return jf.ErrResult("image_data is not valid base64: %v. Send the standard base64 encoding of the image file, without a data: URL prefix.", err), nil
	}
	if decoded.size > maxUploadBytes {
		return jf.ErrResult("image_data decodes to %d bytes, which exceeds the upload limit of %d MiB.", decoded.size, maxUploadBytes>>20), nil
	}
	contentType := http.DetectContentType(decoded.head)
	if !slices.Contains(uploadImageTypes, contentType) {
		return jf.ErrResult("image_data is not a JPEG, PNG, WebP, GIF, or BMP image."), nil
	}
	slotCheck, preErr := inspectImageUploadSlot(ctx, client, rawItemID, itemID, imageType, args.ImageIndex, enabled)
	if preErr != nil {
		return preErr, nil
	}
	endpoint := fmt.Sprintf("/Items/%s/Images/%s", itemID, imageType)
	if args.ImageIndex != nil {
		endpoint = fmt.Sprintf("/Items/%s/Images/%s/%d", itemID, imageType, *args.ImageIndex)
	}
	if err := client.PostRaw(ctx, endpoint, nil, strings.NewReader(decoded.text), int64(len(decoded.text)), contentType); err != nil {
		return jf.WriteErrResult(fmt.Sprintf("Failed to upload image for item '%s'", rawItemID), err, "Check 'list' to see current artwork slots before retrying."), nil
	}
	if args.ImageIndex != nil {
		idx := *args.ImageIndex
		msg := fmt.Sprintf("Image uploaded for item '%s' at %s index %d.", rawItemID, imageType, idx)
		if slotCheck.occupiedIndex {
			msg = fmt.Sprintf("Image uploaded for item '%s' at %s index %d, replacing the previous %s[%d] image in place (Jellyfin keeps no previous artwork history or undo).", rawItemID, imageType, idx, imageType, idx)
		}
		return nil, &jf.ImagesOutput{
			Action:    "upload",
			ItemID:    rawItemID,
			ImageType: imageType,
			SlotIndex: &idx,
			Message:   msg,
		}
	}
	slotIdx := 0
	if slotCheck.multiSlot {
		slotIdx = slotCheck.existingCount
	}
	return nil, &jf.ImagesOutput{
		Action:    "upload",
		ItemID:    rawItemID,
		ImageType: imageType,
		SlotIndex: &slotIdx,
		Message:   formatImageWriteResult("Image uploaded", rawItemID, imageType, slotCheck.existingCount, slotCheck.multiSlot),
	}
}

func handleImagesSetIndex(ctx context.Context, client jf.Client, rawItemID, itemID, imageType string, args jf.ImagesInput, enabled func(string, *mcp.ToolAnnotations) bool) (*mcp.CallToolResult, *jf.ImagesOutput) {
	if !isMultiSlotImageType(imageType) {
		return jf.ErrResult("reorder applies only to multi-image slot types (Backdrop or Screenshot), not %s.", imageType), nil
	}
	if args.ImageIndex == nil || args.NewIndex == nil {
		return jf.ErrResult("image_index and new_index are required for reorder."), nil
	}
	fromIdx, toIdx := *args.ImageIndex, *args.NewIndex
	if fromIdx < 0 || toIdx < 0 {
		return jf.ErrResult("image_index and new_index must be 0 or greater (got image_index=%d, new_index=%d).", fromIdx, toIdx), nil
	}
	var images []map[string]any
	if err := client.Get(ctx, fmt.Sprintf("/Items/%s/Images", itemID), nil, &images); err != nil {
		return imagesAPIErr(rawItemID, err, enabled), nil
	}
	if images != nil {
		slotCount := countImagesOfType(images, imageType)
		if slotCount == 0 {
			return jf.ErrResult("Item '%s' has no %s images to reorder (present artwork slots: %s).", rawItemID, imageType, summarizeImageSlots(images)), nil
		}
		if fromIdx >= slotCount || toIdx >= slotCount {
			return jf.ErrResult("Item '%s' has %d %s %s (valid indices: 0..%d); got image_index=%d, new_index=%d.", rawItemID, slotCount, imageType, plural(slotCount, "image", "images"), slotCount-1, fromIdx, toIdx), nil
		}
	}
	if fromIdx == toIdx {
		return nil, &jf.ImagesOutput{
			Action:    "reorder",
			ItemID:    rawItemID,
			ImageType: imageType,
			SlotIndex: &fromIdx,
			NewIndex:  &toIdx,
			Message:   fmt.Sprintf("%s index %d on item '%s' is already at index %d; nothing changed.", imageType, fromIdx, rawItemID, toIdx),
		}
	}
	endpoint := fmt.Sprintf("/Items/%s/Images/%s/%d/Index", itemID, imageType, fromIdx)
	if err := client.PostNoContent(ctx, endpoint, url.Values{"newIndex": {strconv.Itoa(toIdx)}}, nil); err != nil {
		return jf.WriteErrResult(fmt.Sprintf("Failed to reorder %s image for item '%s'", imageType, rawItemID), err, "Check 'list' to see current artwork indices before retrying."), nil
	}
	return nil, &jf.ImagesOutput{
		Action:    "reorder",
		ItemID:    rawItemID,
		ImageType: imageType,
		SlotIndex: &fromIdx,
		NewIndex:  &toIdx,
		Message:   fmt.Sprintf("Moved %s image from index %d to index %d on item '%s'.", imageType, fromIdx, toIdx, rawItemID),
	}
}

func handleImagesDelete(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, rawItemID, itemID, imageType string, args jf.ImagesInput, enabled func(string, *mcp.ToolAnnotations) bool) (*mcp.CallToolResult, *jf.ImagesOutput) {
	idx := 0
	if args.ImageIndex != nil {
		idx = *args.ImageIndex
	}
	if idx < 0 {
		return jf.ErrResult("image_index must be 0 or greater (got %d).", idx), nil
	}
	var images []map[string]any
	if err := client.Get(ctx, fmt.Sprintf("/Items/%s/Images", itemID), nil, &images); err != nil {
		return imagesAPIErr(rawItemID, err, enabled), nil
	}
	totalTypeBefore := 0
	dimDetail := ""
	if images != nil {
		matched := matchImageSlot(images, imageType, idx)
		if matched == nil {
			return jf.ErrResult("Item '%s' has no %s image at index %d to delete (present artwork slots: %s).", rawItemID, imageType, idx, summarizeImageSlots(images)), nil
		}
		totalTypeBefore = countImagesOfType(images, imageType)
		if w, h := jf.GetIntPtr(matched, "Width"), jf.GetIntPtr(matched, "Height"); w != nil && h != nil {
			dimDetail = fmt.Sprintf(" (%dx%d)", *w, *h)
		}
	}
	warning := fmt.Sprintf("Delete %s image at index %d%s from item '%s'? Its artwork file is permanently removed with no undo.", imageType, idx, dimDetail, rawItemID)
	if pass, gated, status, gateMsg := typedGateOutcome(jf.DestructiveGate(ctx, req, args.Confirm, warning)); gated {
		if pass != nil {
			return pass, nil
		}
		return nil, &jf.ImagesOutput{
			Action:    "delete",
			Status:    status,
			ItemID:    rawItemID,
			ImageType: imageType,
			SlotIndex: &idx,
			Message:   gateMsg,
		}
	}
	endpoint := fmt.Sprintf("/Items/%s/Images/%s/%d", itemID, imageType, idx)
	if !isMultiSlotImageType(imageType) && args.ImageIndex == nil {
		endpoint = fmt.Sprintf("/Items/%s/Images/%s", itemID, imageType)
	}
	if err := client.Del(ctx, endpoint, nil); err != nil {
		return jf.WriteErrResult(fmt.Sprintf("Failed to delete %s image for item '%s'", imageType, rawItemID), err, "Check 'list' to see whether the image remains before retrying."), nil
	}
	msg := fmt.Sprintf("Deleted %s image at index %d from item '%s'.", imageType, idx, rawItemID)
	if images != nil {
		rem := max(0, totalTypeBefore-1)
		msg = fmt.Sprintf("Deleted %s image at index %d from item '%s' (%d %s %s remaining).", imageType, idx, rawItemID, rem, imageType, plural(rem, "image", "images"))
	}
	return nil, &jf.ImagesOutput{
		Action:    "delete",
		ItemID:    rawItemID,
		ImageType: imageType,
		SlotIndex: &idx,
		Message:   msg,
	}
}

func isMultiSlotImageType(imageType string) bool {
	return imageType == "Backdrop" || imageType == "Screenshot"
}

func imagesItemIDHint(enabled func(string, *mcp.ToolAnnotations) bool) string {
	hasSearch := enabled != nil && enabled("jellyfin_search", AnnotReadOnly)
	hasBrowse := enabled != nil && enabled("jellyfin_browse", AnnotReadOnly)
	switch {
	case hasSearch && hasBrowse:
		return "Pass a 32-character hex Jellyfin item ID from jellyfin_search or jellyfin_browse, not a title."
	case hasSearch:
		return "Pass a 32-character hex Jellyfin item ID from jellyfin_search, not a title."
	default:
		return "Pass a 32-character hex Jellyfin item ID, not a title."
	}
}

func imagesAPIErr(rawItemID string, err error, enabled func(string, *mcp.ToolAnnotations) bool) *mcp.CallToolResult {
	var apiErr *jf.APIError
	if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusNotFound) {
		if !jf.IsJellyfinID(rawItemID) {
			return jf.ErrResultWithHint(imagesItemIDHint(enabled), "Invalid or unknown item_id %q (%v).", rawItemID, err)
		}
		return jf.ErrResultWithHint(imagesItemIDHint(enabled), "Jellyfin API error for item '%s': %v", rawItemID, err)
	}
	return jf.ErrResult("Jellyfin API error: %v", err)
}

func summarizeImageSlots(images []map[string]any) string {
	if len(images) == 0 {
		return "none"
	}
	labels := make([]string, 0, len(images))
	for _, img := range images {
		tName := jf.GetString(img, "ImageType")
		idx := 0
		if p := jf.GetIntPtr(img, "ImageIndex"); p != nil {
			idx = *p
		}
		labels = append(labels, fmt.Sprintf("%s[%d]", tName, idx))
	}
	return strings.Join(labels, ", ")
}

func buildItemImageURLWithQuery(baseURL, sanitizedItemID, imageType string, idx int, tag string, extra url.Values) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if u, err := url.Parse(base); err == nil && u.Host != "" {
		u.User = nil
		u.RawQuery = ""
		u.Fragment = ""
		base = strings.TrimRight(u.String(), "/")
	}
	imageURL := fmt.Sprintf("%s/Items/%s/Images/%s/%d", base, sanitizedItemID, imageType, idx)
	q := url.Values{}
	for k, v := range extra {
		q[k] = slices.Clone(v)
	}
	if tag != "" {
		q.Set("tag", tag)
	}
	if len(q) > 0 {
		imageURL += "?" + q.Encode()
	}
	return imageURL
}

func validateImageRenderParams(args jf.ImagesInput, preview bool) (url.Values, string, *mcp.CallToolResult) {
	q := url.Values{}
	maxDim := 16384
	if preview {
		maxDim = 2048
	}
	if args.MaxWidth != nil {
		if *args.MaxWidth <= 0 || *args.MaxWidth > maxDim {
			return nil, "", jf.ErrResult("max_width must be between 1 and %d (got %d).", maxDim, *args.MaxWidth)
		}
		q.Set("maxWidth", strconv.Itoa(*args.MaxWidth))
	} else if preview {
		q.Set("maxWidth", "512")
	}
	if args.MaxHeight != nil {
		if *args.MaxHeight <= 0 || *args.MaxHeight > maxDim {
			return nil, "", jf.ErrResult("max_height must be between 1 and %d (got %d).", maxDim, *args.MaxHeight)
		}
		q.Set("maxHeight", strconv.Itoa(*args.MaxHeight))
	}
	if args.Quality != nil {
		if *args.Quality < 1 || *args.Quality > 100 {
			return nil, "", jf.ErrResult("quality must be between 1 and 100 (got %d).", *args.Quality)
		}
		q.Set("quality", strconv.Itoa(*args.Quality))
	}
	canonFmt := ""
	if rawFmt := strings.TrimSpace(args.Format); rawFmt != "" {
		if strings.EqualFold(rawFmt, "jpeg") {
			rawFmt = "Jpg"
		}
		idx := slices.IndexFunc(imageRenderFormats, func(f string) bool { return strings.EqualFold(f, rawFmt) })
		if idx < 0 {
			return nil, "", jf.ErrResult("format %q is not valid. Use Bmp, Gif, Jpg, Png, Webp, or Svg.", args.Format)
		}
		canonFmt = imageRenderFormats[idx]
		if preview && canonFmt == "Svg" {
			return nil, "", jf.ErrResult("format 'Svg' is not supported for binary get_image previews (use Jpg, Png, Webp, Gif, or Bmp, or call get_url).")
		}
		q.Set("format", canonFmt)
	}
	return q, canonFmt, nil
}

func matchImageSlot(images []map[string]any, imageType string, idx int) map[string]any {
	for _, img := range images {
		if !strings.EqualFold(jf.GetString(img, "ImageType"), imageType) {
			continue
		}
		imgIdx := jf.GetIntPtr(img, "ImageIndex")
		if (imgIdx != nil && *imgIdx == idx) || (imgIdx == nil && idx == 0) {
			return img
		}
	}
	return nil
}

func countImagesOfType(images []map[string]any, imageType string) int {
	n := 0
	for _, img := range images {
		if strings.EqualFold(jf.GetString(img, "ImageType"), imageType) {
			n++
		}
	}
	return n
}

type imageUploadCheck struct {
	existingCount int
	multiSlot     bool
	occupiedIndex bool
}

func inspectImageUploadSlot(ctx context.Context, client jf.Client, rawItemID, itemID, imageType string, targetIdx *int, enabled func(string, *mcp.ToolAnnotations) bool) (imageUploadCheck, *mcp.CallToolResult) {
	check := imageUploadCheck{multiSlot: isMultiSlotImageType(imageType)}
	var images []map[string]any
	if err := client.Get(ctx, fmt.Sprintf("/Items/%s/Images", itemID), nil, &images); err != nil {
		return check, imagesAPIErr(rawItemID, err, enabled)
	}
	check.existingCount = countImagesOfType(images, imageType)
	if targetIdx != nil {
		if !check.multiSlot && *targetIdx > 0 {
			return check, jf.ErrResult("%s is a single-slot image type and supports only index 0 (got image_index=%d).", imageType, *targetIdx)
		}
		if images != nil && matchImageSlot(images, imageType, *targetIdx) != nil {
			check.occupiedIndex = true
			if res := jf.DestructiveDisabledError(ctx); res != nil {
				return check, res
			}
		}
		return check, nil
	}
	if !check.multiSlot && check.existingCount > 0 {
		if res := jf.DestructiveDisabledError(ctx); res != nil {
			return check, res
		}
	}
	return check, nil
}

func formatProviderList(providers []string) string {
	if len(providers) == 0 {
		return "none"
	}
	return strings.Join(providers, ", ")
}

func validateRemoteImageURL(raw string) (string, string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "image_url is required. Use 'remote_list' to find image URLs."
	}
	validated, err := jf.ValidateExternalHTTPURL(trimmed, "image_url")
	if err != nil {
		return "", fmt.Sprintf("image_url %q is invalid: %s.", raw, err)
	}
	return validated, ""
}

func inspectImageSlotWrite(ctx context.Context, client jf.Client, rawItemID, itemID, imageType string, enabled func(string, *mcp.ToolAnnotations) bool) (existingCount int, multiSlot bool, errRes *mcp.CallToolResult) {
	multiSlot = isMultiSlotImageType(imageType)
	var images []map[string]any
	if err := client.Get(ctx, fmt.Sprintf("/Items/%s/Images", itemID), nil, &images); err != nil {
		return 0, multiSlot, imagesAPIErr(rawItemID, err, enabled)
	}
	for _, img := range images {
		if strings.EqualFold(jf.GetString(img, "ImageType"), imageType) {
			existingCount++
		}
	}
	if !multiSlot && existingCount > 0 {
		if res := jf.DestructiveDisabledError(ctx); res != nil {
			return existingCount, multiSlot, res
		}
	}
	return existingCount, multiSlot, nil
}

func formatImageWriteResult(prefix, rawItemID, imageType string, existingCount int, multiSlot bool) string {
	if multiSlot {
		total := existingCount + 1
		return fmt.Sprintf("%s for item '%s' and appended as %s index %d (item now has %d %s %s).", prefix, rawItemID, imageType, existingCount, total, imageType, plural(total, "image", "images"))
	}
	if existingCount > 0 {
		return fmt.Sprintf("%s for item '%s' as %s index 0, replacing the previous %s image in place (Jellyfin keeps no previous artwork history or undo).", prefix, rawItemID, imageType, imageType)
	}
	return fmt.Sprintf("%s for item '%s' as %s index 0 (added to empty %s slot).", prefix, rawItemID, imageType, imageType)
}
