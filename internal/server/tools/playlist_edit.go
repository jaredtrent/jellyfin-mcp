package tools

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

// playlistLocks serializes this server's changes to each playlist. A change
// reads the playlist and writes it in several requests, so two changes to one
// playlist that ran at once would each act on a state the other is replacing.
// A change keeps its playlist locked until it has read the result back, which
// it does even after its own request is cancelled.
type playlistLocks struct {
	mu    sync.Mutex
	locks map[string]*playlistLock
}

// playlistLock is one playlist's lock. It exists while a change holds or
// waits for it, so the map does not grow with every playlist ever edited.
type playlistLock struct {
	ch    chan struct{}
	users int
}

func newPlaylistLocks() *playlistLocks {
	return &playlistLocks{locks: make(map[string]*playlistLock)}
}

// lock waits until no other change to the playlist is running, or until ctx
// ends, and returns the function that releases the playlist.
func (l *playlistLocks) lock(ctx context.Context, playlistID string) (func(), error) {
	key := jf.NormalizeID(playlistID)
	l.mu.Lock()
	pl := l.locks[key]
	if pl == nil {
		pl = &playlistLock{ch: make(chan struct{}, 1)}
		l.locks[key] = pl
	}
	pl.users++
	l.mu.Unlock()
	leave := func() {
		l.mu.Lock()
		pl.users--
		if pl.users == 0 {
			delete(l.locks, key)
		}
		l.mu.Unlock()
	}
	select {
	case pl.ch <- struct{}{}:
		return func() { <-pl.ch; leave() }, nil
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	}
}

// playlistEditEntry names one item in an edit report.
type playlistEditEntry struct {
	ItemID string `json:"item_id"`
	Name   string `json:"name,omitempty"`
}

// playlistEditRequests describes a jf.PlaylistEdit as the requests it sends,
// in the order it sends them.
type playlistEditRequests struct {
	RemoveEveryEntryOf []playlistEditEntry `json:"remove_every_entry_of,omitempty"`
	ThenAppendInOrder  []playlistEditEntry `json:"then_append_in_order,omitempty"`
}

func describeEdit(edit jf.PlaylistEdit, names map[string]string) playlistEditRequests {
	named := func(ids []string) []playlistEditEntry {
		out := make([]playlistEditEntry, 0, len(ids))
		for _, id := range ids {
			out = append(out, playlistEditEntry{ItemID: id, Name: names[id]})
		}
		return out
	}
	return playlistEditRequests{RemoveEveryEntryOf: named(edit.Remove), ThenAppendInOrder: named(edit.Append)}
}

// playlistEdit is one planned edit and what its report says about it.
type playlistEdit struct {
	current, target []string
	names           map[string]string
	requests        playlistEditRequests
	effect          string // the edit's effect, as a sentence
	report          any    // what the edit does, per item
	rebuild         string // the run of entries removed and added back, as a sentence
	hides           bool   // the edit may leave the playlist hidden from the configured user
	userID          string
	userLabel       string
}

func formatPreviewEditRequests(req playlistEditRequests) any {
	summarize := func(entries []playlistEditEntry) any {
		if len(entries) <= 10 {
			return entries
		}
		return map[string]any{
			"count": len(entries),
			"first": entries[:3],
			"last":  entries[len(entries)-2:],
		}
	}
	if len(req.RemoveEveryEntryOf) <= 10 && len(req.ThenAppendInOrder) <= 10 {
		return req
	}
	out := map[string]any{}
	if len(req.RemoveEveryEntryOf) > 0 {
		out["remove_every_entry_of"] = summarize(req.RemoveEveryEntryOf)
	}
	if len(req.ThenAppendInOrder) > 0 {
		out["then_append_in_order"] = summarize(req.ThenAppendInOrder)
	}
	return out
}

func resolvePlaylistEntryIndex(entries []jf.PlaylistEntryWithID, rawToken string) (int, bool) {
	trimmed := strings.TrimSpace(rawToken)
	if trimmed == "" {
		return -1, false
	}
	if at := strings.LastIndexByte(trimmed, '@'); at > 0 && at < len(trimmed)-1 {
		pos, err := strconv.Atoi(trimmed[at+1:])
		if err == nil && pos >= 0 && pos < len(entries) {
			prefixNorm := jf.NormalizeID(trimmed[:at])
			effEntryID := entries[pos].EntryID
			if effEntryID == "" {
				effEntryID = entries[pos].ItemID
			}
			if effEntryID == prefixNorm || entries[pos].ItemID == prefixNorm {
				return pos, true
			}
		}
	}
	norm := jf.NormalizeID(trimmed)
	for i, e := range entries {
		effEntryID := e.EntryID
		if effEntryID == "" {
			effEntryID = e.ItemID
		}
		if effEntryID == norm {
			return i, true
		}
	}
	return -1, false
}

// handlePlaylistEdit carries out the remove_items, deduplicate, and move_item
// actions. Each reads the whole playlist, computes the order it should have,
// and applies the jf.PlaylistEdit that reaches that order (or a direct entryIds
// DELETE when removing unique PlaylistItemIds). The playlist is then read back,
// and the result is judged from what was read: an interrupted edit can leave
// entries removed but not yet added back, and the report then gives the steps
// that finish it.
func handlePlaylistEdit(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, locks *playlistLocks, userID string, args jf.PlaylistsInput) (*mcp.CallToolResult, *jf.PlaylistsOutput, error) {
	args.PlaylistID = strings.TrimSpace(args.PlaylistID)
	rawItemIDs := jf.SplitIDs(args.ItemIDs)
	rawEntryIDs := jf.SplitIDs(args.EntryIDs)
	switch {
	case args.PlaylistID == "":
		return jf.ErrResult("playlist_id is required for '%s' action.", args.Action), nil, nil
	case args.Action == "remove_items" && len(rawItemIDs) == 0 && len(rawEntryIDs) == 0:
		return jf.ErrResult("playlist_id and item_ids are required for 'remove_items' action."), nil, nil
	case args.Action == "move_item" && ((strings.TrimSpace(args.ItemID) == "" && strings.TrimSpace(args.EntryID) == "") || args.NewIndex == nil):
		return jf.ErrResult("playlist_id, item_id, and new_index are required for 'move_item' action."), nil, nil
	}
	dryRun := args.DryRun != nil && *args.DryRun
	if args.Action == "deduplicate" && args.DryRun == nil {
		dryRun = true
	}
	if dryRun && args.Confirm != nil && *args.Confirm {
		if args.DryRun == nil {
			return jf.ErrResult("dry_run defaults to true for '%s'. Pass both dry_run=false and confirm=true to apply a confirmed change (or dry_run=false without confirm to preview confirmation first).", args.Action), nil, nil
		}
		return jf.ErrResult("confirm=true cannot be combined with dry_run=true; pass both dry_run=false and confirm=true to apply a confirmed change."), nil, nil
	}
	if !dryRun && (args.Action == "remove_items" || args.Action == "deduplicate" || args.Action == "move_item") {
		if res := jf.DestructiveDisabledError(ctx); res != nil {
			return res, nil, nil
		}
	}

	resolvedID, resolvedName, err := jf.ResolvePlaylist(ctx, client, userID, args.PlaylistID)
	if err != nil {
		return jf.ResolveErrResult(err), nil, nil
	}
	args.PlaylistID = resolvedID

	unlock, err := locks.lock(ctx, args.PlaylistID)
	if err != nil {
		return jf.ErrResult("Stopped while waiting for another change to this playlist to finish: %v", err), nil, nil
	}
	defer unlock()

	// A call that carries the answer to the confirmation form runs again from
	// the top, on the same progress token for an older client, so it skips the
	// first step's notification to keep the reported progress increasing.
	answeredForm := req != nil && req.Params != nil && len(req.Params.InputResponses) > 0
	if req != nil && req.Params != nil && !answeredForm {
		jf.ReportProgress(ctx, req, 0, 3, "Reading the playlist...")
	}
	usesEntryIDs := (args.Action == "remove_items" && len(rawEntryIDs) > 0 && len(rawItemIDs) == 0) ||
		(args.Action == "move_item" && strings.TrimSpace(args.EntryID) != "")
	var entriesWithIDs []jf.PlaylistEntryWithID
	var entries []jf.PlaylistEntry
	if usesEntryIDs {
		entriesWithIDs, err = jf.FetchPlaylistEntriesWithIDs(ctx, client, args.PlaylistID, userID)
		if err != nil {
			return apiErr("read playlist", err), nil, nil
		}
		entries = make([]jf.PlaylistEntry, len(entriesWithIDs))
		for i, ew := range entriesWithIDs {
			entries[i] = ew.PlaylistEntry
		}
	} else {
		entries, err = jf.FetchPlaylistEntries(ctx, client, args.PlaylistID, userID)
		if err != nil {
			return apiErr("read playlist", err), nil, nil
		}
		entriesWithIDs = make([]jf.PlaylistEntryWithID, len(entries))
		for i, ent := range entries {
			entriesWithIDs[i] = jf.PlaylistEntryWithID{PlaylistEntry: ent, EntryID: ent.ItemID, RawEntryID: ent.ItemID}
		}
	}
	playlist := resolvedName
	if playlist == "" {
		playlist = itemName(ctx, client, args.PlaylistID, userID)
	}
	e := playlistEdit{current: jf.PlaylistEntryItemIDs(entries), names: make(map[string]string, len(entries)), userID: userID}
	for _, entry := range entries {
		e.names[entry.ItemID] = entry.Name
	}

	var warning string
	var directEntryDeleteIDs []string
	switch args.Action {
	case "deduplicate":
		e.target = jf.DedupeTarget(e.current)
		if len(e.target) == len(e.current) {
			return nil, &jf.PlaylistsOutput{
				Action:       args.Action,
				PlaylistID:   args.PlaylistID,
				PlaylistName: playlist,
				Message:      "No duplicate entries found in playlist.",
			}, nil
		}
		e.report = duplicateReport(e.current, e.names)
		removing := len(e.current) - len(e.target)
		e.effect = fmt.Sprintf("%d duplicate %s, and the first entry of each item keeps its position.", removing, plural(removing, "entry is removed", "entries are removed"))
		var dupIDs []string
		for _, r := range e.report.([]map[string]any) {
			dupIDs = append(dupIDs, r["item_id"].(string))
		}
		warning = fmt.Sprintf("Remove %d duplicate %s of %s from playlist '%s'? The first entry of each stays in place.", removing, plural(removing, "entry", "entries"), nameList(dupIDs, e.names), playlist)

	case "remove_items":
		if len(rawEntryIDs) > 0 && len(rawItemIDs) == 0 {
			dropIdx := make(map[int]bool, len(rawEntryIDs))
			var missingEntries []string
			var matchedNames []string
			var matchedRows []map[string]any
			for _, rawTok := range rawEntryIDs {
				idx, ok := resolvePlaylistEntryIndex(entriesWithIDs, rawTok)
				if !ok {
					missingEntries = append(missingEntries, rawTok)
					continue
				}
				if !dropIdx[idx] {
					dropIdx[idx] = true
					ent := entriesWithIDs[idx]
					matchedNames = append(matchedNames, ent.ItemID)
					matchedRows = append(matchedRows, map[string]any{
						"position": idx,
						"entry_id": rawTok,
						"item_id":  ent.ItemID,
						"name":     ent.Name,
					})
				}
			}
			if len(dropIdx) == 0 {
				return jf.ErrResult("None of the entry_ids matched entries in the playlist, so nothing was removed. Use 'get' to list each entry's entry_id and position."), nil, nil
			}
			e.target = make([]string, 0, len(entriesWithIDs)-len(dropIdx))
			keptEntryIDs := make(map[string]bool, len(entriesWithIDs))
			for i, ent := range entriesWithIDs {
				effID := ent.EntryID
				if effID == "" {
					effID = ent.ItemID
				}
				if dropIdx[i] {
					continue
				}
				e.target = append(e.target, ent.ItemID)
				keptEntryIDs[effID] = true
			}
			// Use direct entryIds DELETE when every dropped entry has an EntryID not shared by any kept entry.
			canDirectDelete := true
			for i := range entriesWithIDs {
				if !dropIdx[i] {
					continue
				}
				effID := entriesWithIDs[i].EntryID
				rawID := entriesWithIDs[i].RawEntryID
				if effID == "" || keptEntryIDs[effID] {
					canDirectDelete = false
					break
				}
				if rawID == "" {
					rawID = effID
				}
				if !slices.Contains(directEntryDeleteIDs, rawID) {
					directEntryDeleteIDs = append(directEntryDeleteIDs, rawID)
				}
			}
			if !canDirectDelete {
				directEntryDeleteIDs = nil
			}
			rep := map[string]any{"removed_entries": matchedRows}
			if len(missingEntries) > 0 {
				rep["not_in_playlist"] = missingEntries
			}
			e.report = rep
			entryCount := len(dropIdx)
			e.effect = fmt.Sprintf("Removed %d exact %s from the playlist.", entryCount, plural(entryCount, "entry", "entries"))
			warning = fmt.Sprintf("Remove %d exact %s (%s) from playlist '%s'? Other entries in the playlist stay in place.", entryCount, plural(entryCount, "entry", "entries"), nameList(matchedNames, e.names), playlist)
			if len(missingEntries) > 0 {
				warning += fmt.Sprintf(" Not in playlist (skipped): %s.", strings.Join(missingEntries, ", "))
			}
			break
		}

		var removing, missing []string
		present := make(map[string]bool, len(e.current))
		for _, id := range e.current {
			present[id] = true
		}
		for _, raw := range rawItemIDs {
			id := jf.NormalizeID(raw)
			switch {
			case !present[id]:
				missing = append(missing, raw)
			case !slices.Contains(removing, id):
				removing = append(removing, id)
			}
		}
		if len(removing) == 0 {
			return jf.ErrResult("None of the item_ids are in the playlist, so nothing was removed. Use 'get' to list its entries."), nil, nil
		}
		e.target = jf.RemoveTarget(e.current, removing)
		counts := make(map[string]int, len(removing))
		for _, id := range e.current {
			counts[id]++
		}
		removed := make([]map[string]any, 0, len(removing))
		for _, id := range removing {
			removed = append(removed, map[string]any{"item_id": id, "name": e.names[id], "entries": counts[id]})
		}
		result := map[string]any{"removed": removed}
		if len(missing) > 0 {
			result["not_in_playlist"] = missing
		}
		e.report = result
		entryCount := len(e.current) - len(e.target)
		e.effect = fmt.Sprintf("Every entry of %d %s is removed (%d %s).", len(removing), plural(len(removing), "item", "items"), entryCount, plural(entryCount, "entry", "entries"))
		warning = fmt.Sprintf("Remove %s from playlist '%s'? Every entry of %s is removed (%d %s).", nameList(removing, e.names), playlist, plural(len(removing), "the item", "these items"), entryCount, plural(entryCount, "entry", "entries"))
		if len(missing) > 0 {
			warning += fmt.Sprintf(" Not in playlist (skipped): %s.", strings.Join(missing, ", "))
		}

	case "move_item":
		if strings.TrimSpace(args.EntryID) != "" {
			if *args.NewIndex < 0 {
				return jf.ErrResult("new_index must be 0 or greater. Use 'get' to list the playlist's entries."), nil, nil
			}
			from, ok := resolvePlaylistEntryIndex(entriesWithIDs, args.EntryID)
			if !ok {
				return jf.ErrResult("entry_id %q is not in the playlist. Use 'get' to list each entry's entry_id and position.", args.EntryID), nil, nil
			}
			for _, ew := range entriesWithIDs {
				if ew.EntryID != ew.ItemID {
					return jf.ErrResult("Cannot make this edit, so nothing was changed: the server reported an entry ID for %q that differs from its item ID, so removing entries by item ID would not match them.", ew.Name), nil, nil
				}
			}
			e.target, err = jf.MoveAtTarget(e.current, from, *args.NewIndex)
			if err != nil {
				return jf.ErrResult("%v. Use 'get' to list the playlist's entries.", err), nil, nil
			}
			item := entries[from].ItemID
			position := min(*args.NewIndex, len(e.current)-1)
			if slices.Equal(e.target, e.current) {
				return nil, &jf.PlaylistsOutput{
					Action:       args.Action,
					PlaylistID:   args.PlaylistID,
					PlaylistName: playlist,
					Message:      fmt.Sprintf("Moving '%s' (position %d) to position %d leaves the playlist unchanged.", e.names[item], from, position),
				}, nil
			}
			e.effect = fmt.Sprintf("Entry %d ('%s') moves to position %d.", from, e.names[item], position)
			warning = fmt.Sprintf("Move entry %d ('%s') to position %d in playlist '%s'?", from, e.names[item], position, playlist)
			break
		}

		item := jf.NormalizeID(args.ItemID)
		e.target, err = jf.MoveTarget(e.current, item, *args.NewIndex)
		if err != nil {
			return jf.ErrResult("%v. Use 'get' to list the playlist's entries.", err), nil, nil
		}
		// MoveTarget places the entry at new_index, or last when new_index is
		// past the end.
		position := min(*args.NewIndex, len(e.current)-1)
		if slices.Equal(e.target, e.current) {
			return nil, &jf.PlaylistsOutput{
				Action:       args.Action,
				PlaylistID:   args.PlaylistID,
				PlaylistName: playlist,
				Message:      fmt.Sprintf("Moving the first entry of '%s' to position %d leaves the playlist unchanged.", e.names[item], position),
			}, nil
		}
		e.effect = fmt.Sprintf("The first entry of '%s' moves to position %d.", e.names[item], position)
		warning = fmt.Sprintf("Move the first entry of '%s' to position %d in playlist '%s'?", e.names[item], position, playlist)
	}

	var edit jf.PlaylistEdit
	if len(directEntryDeleteIDs) > 0 {
		edit = jf.PlaylistEdit{Remove: directEntryDeleteIDs}
		e.requests = playlistEditRequests{
			RemoveEveryEntryOf: func() []playlistEditEntry {
				out := make([]playlistEditEntry, 0, len(directEntryDeleteIDs))
				for _, id := range directEntryDeleteIDs {
					out = append(out, playlistEditEntry{ItemID: id})
				}
				return out
			}(),
		}
	} else {
		edit = jf.PlanPlaylistEdit(e.current, e.target)
		e.hides, err = jf.CheckPlaylistEdit(ctx, client, userID, entries, edit)
		if err != nil {
			return jf.ErrResult("Cannot make this edit, so nothing was changed: %v.", err), nil, nil
		}
		e.requests = describeEdit(edit, e.names)
		if len(edit.Append) > 0 {
			e.rebuild = fmt.Sprintf("To keep the order, the last %d %s removed and added back at the end.", len(edit.Append), plural(len(edit.Append), "entry is", "entries are"))
		}
	}
	if e.hides {
		e.userLabel = userName(ctx, client, userID)
		e.effect += fmt.Sprintf(" This removes every entry user '%s' can see, so the playlist may disappear for them: Jellyfin 12 hides a playlist from a user with a parental rating limit while all of its remaining entries are above that limit.", e.userLabel)
	}
	if warning != "" {
		for _, extra := range []string{e.rebuild, hidesSentence(e)} {
			if extra != "" {
				warning += " " + extra
			}
		}
	}

	if dryRun {
		msg := "Dry run, no changes made.\n\n" + e.effect
		if e.report != nil {
			msg += "\n\n" + jf.FormatJSON(e.report)
		}
		if e.rebuild != "" {
			msg += "\n\n" + e.rebuild
		}
		msg += "\n\nThe edit sends these requests:\n\n" + jf.FormatJSON(formatPreviewEditRequests(e.requests))
		msg += "\n\nTo apply it, call again with dry_run=false"
		if warning != "" {
			msg += "; the user is asked to confirm"
		}
		return nil, &jf.PlaylistsOutput{
			Action:       args.Action,
			Status:       "dry_run",
			PlaylistID:   args.PlaylistID,
			PlaylistName: playlist,
			Message:      msg + ".",
		}, nil
	}

	// A delete with an API key is not checked against the playlist's owner,
	// so every edit confirms before prompting or writing that the configured
	// user may edit it. Skip repeating the probe on the second leg of a native
	// confirmation form, which already probed before showing the form.
	if !answeredForm {
		if err := jf.CheckPlaylistEditable(ctx, client, args.PlaylistID, userID); err != nil {
			return jf.ErrResult("Nothing was changed: checking that user %s may edit this playlist failed (%v). "+
				"Playlist changes act as the configured user (JELLYFIN_USER_ID), who must own the playlist or have edit access to it.", userID, err), nil, nil
		}
	}

	if warning != "" {
		if pass, gated, status, msg := typedGateOutcome(jf.DestructiveGate(ctx, req, args.Confirm, warning)); gated {
			if pass != nil {
				return pass, nil, nil
			}
			return nil, &jf.PlaylistsOutput{
				Action:       args.Action,
				Status:       status,
				PlaylistID:   args.PlaylistID,
				PlaylistName: playlist,
				Message:      msg,
			}, nil
		}
	}

	// Once the first write is sent, the edit and its check run to completion
	// even if the request is cancelled, because stopping between the delete
	// and the append would leave entries missing.
	writeCtx := context.WithoutCancel(ctx)
	jf.ReportProgress(ctx, req, 1, 3, "Editing the playlist...")
	applyErr := jf.ApplyPlaylistEdit(writeCtx, client, args.PlaylistID, userID, edit)

	jf.ReportProgress(ctx, req, 2, 3, "Checking the result...")
	afterWithIDs, readErr := jf.FetchPlaylistEntriesWithIDs(writeCtx, client, args.PlaylistID, userID)
	if readErr != nil {
		afterWithIDs, readErr = jf.FetchPlaylistEntriesWithIDs(writeCtx, client, args.PlaylistID, userID)
	}
	var result *mcp.CallToolResult
	if readErr != nil {
		result = e.unreadResult(applyErr, readErr)
	} else {
		afterIDs := make([]string, len(afterWithIDs))
		for i, ew := range afterWithIDs {
			afterIDs[i] = ew.ItemID
		}
		result = e.checkedResult(applyErr, afterIDs)
	}
	if result.IsError {
		log.Printf("jellyfin_playlists %s on playlist %s: %s", args.Action, args.PlaylistID, resultText(result))
		return result, nil, nil
	}
	return nil, &jf.PlaylistsOutput{
		Action:       args.Action,
		PlaylistID:   args.PlaylistID,
		PlaylistName: playlist,
		Message:      resultText(result),
	}, nil
}

// hidesSentence is the confirmation's note that the edit may hide the
// playlist from the configured user.
func hidesSentence(e playlistEdit) string {
	if !e.hides {
		return ""
	}
	return fmt.Sprintf("The playlist may then disappear for user '%s', whose parental rating limit hides a playlist whose remaining entries are all above it.", e.userLabel)
}

// finishSteps gives the edit's own requests as steps that reach its target
// from any state the edit can stop in, including an unchanged and a finished
// one: every appended item is also a removed one, so removing every entry of
// the removed items leaves the part the edit keeps, and the append completes
// it.
func (e playlistEdit) finishSteps() string {
	steps := "run remove_items with every item in remove_every_entry_of"
	if len(e.requests.ThenAppendInOrder) == 0 {
		steps += " (a reply that none of them are in the playlist means this is already done)."
	} else {
		steps += " (a reply that none of them are in the playlist is fine), then add_items with then_append_in_order in the order shown."
	}
	return steps + "\n\n" + jf.FormatJSON(e.requests)
}

// unreadResult reports an edit whose playlist could not be read back.
func (e playlistEdit) unreadResult(applyErr, readErr error) *mcp.CallToolResult {
	if applyErr == nil && e.hides && jf.HasHTTPStatus(readErr, http.StatusNotFound) {
		return jf.TextResult(e.effect + fmt.Sprintf("\n\nEvery request succeeded. The playlist can no longer be found as user '%s', which is expected after removing every entry they can see.", e.userLabel))
	}
	var msg string
	if applyErr == nil {
		msg = fmt.Sprintf("Every request succeeded, but the playlist could not be read back to confirm the result (%v). If a later read shows another order, these steps reach the intended one from any state: ", readErr)
	} else {
		msg = fmt.Sprintf("The edit reported an error (%v), and the playlist could not be read back to check its state (%v). Once the playlist can be read, these steps finish the edit from whatever state it is in: ", applyErr, readErr)
	}
	return jf.ErrResult("%s%s", msg, e.finishSteps())
}

// checkedResult judges an edit by the playlist read back after it. Entries of
// items the edit's snapshot did not contain were added by someone else during
// the edit; they are left where they are and not counted against the result.
func (e playlistEdit) checkedResult(applyErr error, after []string) *mcp.CallToolResult {
	snapshot := make(map[string]bool, len(e.current))
	for _, id := range e.current {
		snapshot[id] = true
	}
	var own, others []string
	for _, id := range after {
		switch {
		case snapshot[id]:
			own = append(own, id)
		case !slices.Contains(others, id):
			others = append(others, id)
		}
	}
	othersNote := ""
	if len(others) > 0 {
		othersNote = fmt.Sprintf("\n\nEntries of these items were added by someone else during the edit and were left in place: %s", jf.FormatJSON(others))
	}

	switch {
	case slices.Equal(own, e.target):
		msg := e.effect
		if e.report != nil {
			msg += "\n\n" + jf.FormatJSON(e.report)
		}
		if e.rebuild != "" {
			msg += "\n\n" + e.rebuild
		}
		if applyErr != nil {
			msg += fmt.Sprintf("\n\nA request reported an error (%v), but the playlist was read back and has the intended order.", applyErr)
		}
		return jf.TextResult(msg + othersNote)

	case jf.OutcomeUnknown(applyErr):
		// Jellyfin may still apply the request that failed, so what was read
		// back need not be the playlist's final state.
		return jf.ErrResult("The edit stopped at a request whose outcome is unknown (%v). Jellyfin may still apply it, so the playlist read back afterward, with %d of its own entries where the intended result has %d, may not be its final state. "+
			"Check the playlist with 'get' after a short wait. If it does not have the intended order, these steps reach it from any state the edit can leave: %s%s",
			applyErr, len(own), len(e.target), e.finishSteps(), othersNote)

	case applyErr != nil && slices.Equal(own, e.current):
		return jf.ErrResult("Nothing was changed: %v.%s", applyErr, othersNote)
	}

	msg := "The edit did not produce the expected order"
	if applyErr != nil {
		msg = fmt.Sprintf("The edit stopped partway (%v)", applyErr)
	}
	msg += fmt.Sprintf(". The playlist now has %d of its own entries, and the intended result has %d.", len(own), len(e.target))
	remaining := describeEdit(jf.PlanPlaylistEdit(own, e.target), e.names)
	switch {
	case len(remaining.RemoveEveryEntryOf) > 0 && len(remaining.ThenAppendInOrder) > 0:
		msg += " To finish it, run remove_items with every item in remove_every_entry_of, then add_items with then_append_in_order in the order shown:"
	case len(remaining.ThenAppendInOrder) > 0:
		msg += " To finish it, run add_items with then_append_in_order in the order shown:"
	default:
		msg += " To finish it, run remove_items with every item in remove_every_entry_of:"
	}
	return jf.ErrResult("%s\n\n%s%s", msg, jf.FormatJSON(remaining), othersNote)
}

// duplicateReport lists each item with more than one entry, in the order of
// its first entry.
func duplicateReport(entries []string, names map[string]string) []map[string]any {
	counts := make(map[string]int, len(entries))
	for _, id := range entries {
		counts[id]++
	}
	var out []map[string]any
	for _, id := range jf.DedupeTarget(entries) {
		if counts[id] > 1 {
			out = append(out, map[string]any{
				"item_id":     id,
				"name":        names[id],
				"occurrences": counts[id],
				"removing":    counts[id] - 1,
			})
		}
	}
	return out
}

func resultText(result *mcp.CallToolResult) string {
	var text string
	for _, c := range result.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text += tc.Text
		}
	}
	return text
}

// addItemsFailure reports an add_items call whose append failed after sent of
// its item IDs were in requests that succeeded. The failed request may have
// been applied anyway, so the playlist is counted again: a count that moved
// shows the add was at least partly applied, and an outcome-unknown error
// means Jellyfin may still apply it.
func addItemsFailure(ctx context.Context, client jf.Client, args jf.PlaylistsInput, userID string, before, sent int, err error) *mcp.CallToolResult {
	after, countErr := jf.CountPlaylistEntries(ctx, client, args.PlaylistID, userID)
	moved := countErr == nil && after != before
	if sent == 0 && !moved && !jf.OutcomeUnknown(err) {
		msg := fmt.Sprintf("Jellyfin API error: Failed to add items: %v.", err)
		if jf.HasHTTPStatus(err, http.StatusForbidden, http.StatusNotFound) {
			msg += " Adding acts as the configured user (JELLYFIN_USER_ID), who must own the playlist or have edit access to it."
		}
		return jf.ErrResult("%s", msg)
	}
	msg := fmt.Sprintf("Adding stopped at a failed request (%v). %d of the %d item IDs were in requests that succeeded.", err, sent, len(args.ItemIDs))
	if countErr == nil {
		msg += fmt.Sprintf(" The playlist went from %d to %d entries.", before, after)
	}
	if jf.OutcomeUnknown(err) {
		msg += " The failed request's outcome is unknown, and Jellyfin may still apply it,"
	} else {
		msg += " The failed request may have been applied,"
	}
	msg += " so check the playlist with 'get' before adding the rest. These item IDs were not confirmed as added:\n\n" + jf.FormatJSON(args.ItemIDs[sent:])
	return jf.ErrResult("%s", msg)
}

// itemName returns the item's name for a message, or its
// ID when the name cannot be read.
func itemName(ctx context.Context, client jf.Client, itemID, userID string) string {
	var item map[string]any
	if userID == "" {
		userID, _ = client.GetUserID(ctx)
	}
	params := url.Values{}
	if userID != "" {
		params.Set("UserId", userID)
	}
	if err := client.Get(ctx, "/Items/"+jf.SanitizeID(itemID), params, &item); err == nil {
		if name := jf.GetString(item, "Name"); name != "" {
			return name
		}
	}
	return itemID
}

// playlistDeleteResolveErr formats a playlist resolution error for delete,
// stating explicitly that no items changed when the ID or name was rejected.
func playlistDeleteResolveErr(err error) *mcp.CallToolResult {
	res := jf.ResolveErrResult(err)
	txt := resultText(res)
	if !strings.HasPrefix(txt, "Jellyfin error:") {
		return jf.ErrResult("%s No items changed.", txt)
	}
	return res
}

// inspectPlaylistForDelete checks GET /Items/{id} before showing a delete
// prompt, refusing non-playlist items, missing IDs, and explicit CanDelete=false
// responses before the gate.
func inspectPlaylistForDelete(ctx context.Context, client jf.Client, playlistID, userID string) (map[string]any, string, *mcp.CallToolResult) {
	var item map[string]any
	if userID == "" {
		userID, _ = client.GetUserID(ctx)
	}
	params := url.Values{"Fields": {"ChildCount,CanDelete"}}
	if userID != "" {
		params.Set("UserId", userID)
	}
	if err := client.Get(ctx, "/Items/"+jf.SanitizeID(playlistID), params, &item); err != nil {
		if jf.HasHTTPStatus(err, http.StatusNotFound, http.StatusBadRequest) {
			return nil, "", jf.ErrResult("No playlist has ID '%s'; use jellyfin_playlists action='list' to find playlists. No items changed.", playlistID)
		}
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) || ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, "", jf.ResolveErrResult(err)
		}
		return nil, playlistID, nil
	}
	typ := jf.GetString(item, "Type")
	name := jf.GetString(item, "Name")
	if typ != "" && !strings.EqualFold(typ, "Playlist") {
		if name != "" {
			return nil, "", jf.ErrResult("Item '%s' (ID '%s') is a %s, not a playlist. jellyfin_playlists operates only on playlists; use action='list' to find playlists. No items changed.", name, playlistID, typ)
		}
		return nil, "", jf.ErrResult("Item '%s' is a %s, not a playlist. jellyfin_playlists operates only on playlists; use action='list' to find playlists. No items changed.", playlistID, typ)
	}
	if rawCanDel, hasCanDel := item["CanDelete"]; hasCanDel && rawCanDel != nil && !jf.GetBool(item, "CanDelete") {
		label := name
		if label == "" {
			label = playlistID
		}
		return nil, "", jf.ErrResult("Nothing was changed: user '%s' does not have delete permission on playlist '%s'.", userName(ctx, client, userID), label)
	}
	if name == "" {
		name = playlistID
	}
	return item, name, nil
}

// requirePlaylistName checks GET /Items/{id} before showing a prompt when
// ResolvePlaylist did not already supply a name, refusing non-playlist items
// and HTTP or transport errors before the gate.
func requirePlaylistName(ctx context.Context, client jf.Client, playlistID, userID string) (string, *mcp.CallToolResult) {
	_, name, errRes := inspectPlaylistForDelete(ctx, client, playlistID, userID)
	return name, errRes
}

const missingItemIDHint = "Use jellyfin_search or jellyfin_browse (if find-media is enabled) to find valid item IDs first."

// requireItemName looks up itemID's display name before a preview or confirmation
// prompt, returning a recovery error when Jellyfin reports the item missing.
func requireItemName(ctx context.Context, client jf.Client, itemID, userID string) (string, *mcp.CallToolResult) {
	var item map[string]any
	if userID == "" {
		userID, _ = client.GetUserID(ctx)
	}
	params := url.Values{}
	if userID != "" {
		params.Set("UserId", userID)
	}
	if err := client.Get(ctx, "/Items/"+jf.SanitizeID(itemID), params, &item); err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusNotFound) {
			return "", jf.ErrResultWithHint(missingItemIDHint, "Item %q was not found: %v", itemID, err)
		}
		return "", jf.ErrResult("Jellyfin API error: %v", err)
	}
	if name := jf.GetString(item, "Name"); name != "" {
		return name, nil
	}
	return itemID, nil
}

// requireItemNames looks up display names for ids in one /Items request before a
// preview or confirmation prompt, failing when any requested ID is missing.
func requireItemNames(ctx context.Context, client jf.Client, ids []string, userID string) (map[string]string, *mcp.CallToolResult) {
	names := make(map[string]string, len(ids))
	var out struct {
		Items []map[string]any `json:"Items"`
	}
	params := url.Values{"Ids": {jf.JoinIDs(ids)}}
	if userID != "" {
		params.Set("UserId", userID)
	}
	if err := client.Get(ctx, "/Items", params, &out); err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusNotFound) {
			return nil, jf.ErrResultWithHint(missingItemIDHint, "One or more item_ids could not be found: %v", err)
		}
		return nil, jf.ErrResult("Jellyfin API error: %v", err)
	}
	if out.Items == nil {
		return names, nil
	}
	present := make(map[string]bool, len(out.Items))
	for _, it := range out.Items {
		norm := jf.NormalizeID(jf.GetString(it, "Id"))
		if norm != "" {
			present[norm] = true
			names[norm] = jf.GetString(it, "Name")
		}
	}
	for _, id := range ids {
		if !present[jf.NormalizeID(id)] {
			return nil, jf.ErrResultWithHint(missingItemIDHint, "Item %q was not found.", id)
		}
	}
	return names, nil
}

// nameList names up to three items for a confirmation message, then counts
// the rest.
func nameList(ids []string, names map[string]string) string {
	quoted := make([]string, 0, len(ids))
	for i, id := range ids {
		if i == 3 {
			quoted = append(quoted, fmt.Sprintf("%d more", len(ids)-3))
			break
		}
		name := names[id]
		if name == "" {
			name = names[jf.NormalizeID(id)]
		}
		if name == "" {
			name = id
		}
		quoted = append(quoted, "'"+name+"'")
	}
	return strings.Join(quoted, ", ")
}
