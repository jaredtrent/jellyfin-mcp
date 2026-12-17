package tools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

const maxPlaybackMessageRunes = 1000

func RegisterPlaybackTools(server *mcp.Server, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool) {
	registerSessionsTool(server, client, enabled)

	if !enabled("jellyfin_playback", AnnotWriteOp) {
		return
	}
	playActions := MultiActionCatalogs["jellyfin_playback"]
	playSchema := jf.WithEnums[jf.PlaybackInput](map[string][]any{
		"action": playActions.AllEnum(),
	})
	for _, nonNegField := range []string{"start_index", "start_position_ticks", "seek_position_ticks", "timeout_ms", "audio_stream_index"} {
		jf.WithPropBounds(playSchema, nonNegField, jf.Ptr(0.0), nil)
	}
	jf.WithPropBounds(playSchema, "subtitle_stream_index", jf.Ptr(-1.0), nil)
	jf.WithPropBounds(playSchema, "volume", jf.Ptr(0.0), jf.Ptr(100.0))
	jf.WithPropBounds(playSchema, "max_streaming_bitrate", jf.Ptr(1.0), nil)
	mcp.AddTool(server, &mcp.Tool{
		Name:         "jellyfin_playback",
		Title:        "Playback & Remote Control",
		InputSchema:  playSchema,
		OutputSchema: jf.SchemaFor[jf.PlaybackCommandOutput](),
		Description: "Not possible in Jellyfin (API limits, not --disable-destructive): sleep timer, scheduled play/stop/volume/messages, volume fade/ramp, remote queue read or item removal, message dismiss or read receipts, or TV power/HDMI/hardware/CEC volume. " +
			"Sends playback, queue, transport, stream, volume, message, and UI commands to one client session. " +
			"List sessions with jellyfin_sessions first; ask when multiple sessions match or before PlayNow/PlayShuffle/PlayInstantMix/Stop/GoHome interrupts playback, and never guess media_source_id or stream indexes (ask the user when stream lookup tools are absent). " +
			"Play* expands containers and tunes LiveTvChannel IDs; SyncPlay group sync is not exposed (offer single-session PlayNow). " +
			"When an ask hits a limit above, do not call jellyfin_playback: name the layer, address every unmet part, and offer the nearest option.",
		Annotations: AnnotWriteOp,
	}, func(ctx context.Context, req *mcp.CallToolRequest, args jf.PlaybackInput) (*mcp.CallToolResult, *jf.PlaybackCommandOutput, error) {
		return dispatchPlaybackCommand(ctx, client, args)
	})
}

type playbackSessionTarget struct {
	id      string
	session map[string]any
	label   string
	out     jf.PlaybackCommandOutput
}

func dispatchPlaybackCommand(ctx context.Context, client jf.Client, args jf.PlaybackInput) (*mcp.CallToolResult, *jf.PlaybackCommandOutput, error) {
	v, errRes := validatePlaybackParams(args)
	if errRes != nil {
		return errRes, nil, nil
	}
	sessionID, session, errRes := controllableSession(ctx, client, args.SessionID)
	if errRes != nil {
		return errRes, nil, nil
	}
	t := playbackSessionTarget{
		id:      sessionID,
		session: session,
		label:   sessionTargetLabel(session),
		out:     newPlaybackOutput(args.Action, session),
	}

	switch args.Action {
	case "PlayNow", "PlayNext", "PlayLast", "PlayShuffle", "PlayInstantMix":
		return handlePlaybackPlay(ctx, client, t, args, v)
	case "Pause", "Unpause", "PlayPause", "Stop", "NextTrack", "PreviousTrack", "Rewind", "FastForward":
		return handlePlaybackTransport(ctx, client, t, args.Action)
	case "Seek":
		return handlePlaybackSeek(ctx, client, t, args, v)
	case "Mute", "Unmute", "ToggleMute":
		return handlePlaybackMute(ctx, client, t, args.Action)
	case "VolumeUp", "VolumeDown":
		return handlePlaybackVolumeStep(ctx, client, t, args.Action)
	case "SetVolume":
		return handlePlaybackSetVolume(ctx, client, t, *args.Volume)
	case "SetAudioStreamIndex":
		return handlePlaybackSetAudioStream(ctx, client, t, *args.AudioStreamIndex)
	case "SetSubtitleStreamIndex":
		return handlePlaybackSetSubtitleStream(ctx, client, t, *args.SubtitleStreamIndex)
	case "SetMaxStreamingBitrate":
		return handlePlaybackSetBitrate(ctx, client, t, *args.MaxStreamingBitrate)
	case "SendMessage":
		return handlePlaybackSendMessage(ctx, client, t, args, v)
	case "GoHome", "GoToSettings", "ChannelUp", "ChannelDown":
		return handlePlaybackSystemUI(ctx, client, t, args.Action)
	case "DisplayContent":
		return handlePlaybackDisplayContent(ctx, client, t, v.targetItem)
	default:
		return MultiActionCatalogs["jellyfin_playback"].InvalidActionErr(args.Action), nil, nil
	}
}

func handlePlaybackPlay(ctx context.Context, client jf.Client, t playbackSessionTarget, args jf.PlaybackInput, v validatedPlaybackArgs) (*mcp.CallToolResult, *jf.PlaybackCommandOutput, error) {
	items, containerExpanded, itemErr := resolvePlayableItems(ctx, client, t.session, v.resolvedIDs)
	if itemErr != nil {
		return itemErr, nil, nil
	}
	params := url.Values{"PlayCommand": {args.Action}}
	for _, it := range items {
		params.Add("ItemIds", it.ID)
	}
	if args.StartIndex != nil {
		params.Set("StartIndex", strconv.Itoa(*args.StartIndex))
	}
	if v.startTicks != nil {
		params.Set("StartPositionTicks", strconv.FormatInt(*v.startTicks, 10))
	}
	if v.mediaSourceID != "" {
		params.Set("MediaSourceId", v.mediaSourceID)
	}
	if args.AudioStreamIndex != nil {
		params.Set("AudioStreamIndex", strconv.Itoa(*args.AudioStreamIndex))
	}
	if args.SubtitleStreamIndex != nil {
		params.Set("SubtitleStreamIndex", strconv.Itoa(*args.SubtitleStreamIndex))
	}
	if err := client.PostNoContent(ctx, fmt.Sprintf("/Sessions/%s/Playing", t.id), params, nil); err != nil {
		return playbackWriteErr("Failed to send playback command", err, "Check active sessions with jellyfin_sessions list before retrying."), nil, nil
	}
	t.out.Items = items
	t.out.ContainerExpanded = containerExpanded
	if v.startTicks != nil {
		t.out.Position = jf.FormatClockTicks(*v.startTicks)
	}
	itemLabel := formatPlaybackItemList(items)
	var optNotes []string
	if v.startTicks != nil {
		optNotes = append(optNotes, fmt.Sprintf("start at %s", jf.FormatClockTicks(*v.startTicks)))
	}
	if v.mediaSourceID != "" {
		optNotes = append(optNotes, fmt.Sprintf("media_source_id=%s", v.mediaSourceID))
	}
	if args.AudioStreamIndex != nil {
		optNotes = append(optNotes, fmt.Sprintf("audio_stream_index=%d", *args.AudioStreamIndex))
	}
	if args.SubtitleStreamIndex != nil {
		optNotes = append(optNotes, fmt.Sprintf("subtitle_stream_index=%d", *args.SubtitleStreamIndex))
	}
	optClause := ""
	if len(optNotes) > 0 {
		optClause = " (" + strings.Join(optNotes, ", ") + ")"
	}
	switch args.Action {
	case "PlayNow", "PlayShuffle", "PlayInstantMix":
		t.out.Status = "relayed"
		if intr := sessionInterruptedSummary(t.session); intr != "" {
			t.out.InterruptedItem = intr
			t.out.Summary = fmt.Sprintf("Sent %s for %s%s to %s (interrupted %s). HTTP 204 confirms command relay only; call jellyfin_sessions list to verify playback started.", args.Action, itemLabel, optClause, t.label, intr)
		} else {
			t.out.Summary = fmt.Sprintf("Sent %s for %s%s to %s. HTTP 204 confirms command relay only; call jellyfin_sessions list to verify playback started.", args.Action, itemLabel, optClause, t.label)
		}
	case "PlayNext":
		t.out.Status = "queued_next"
		t.out.Summary = fmt.Sprintf("Queued next on %s: %s%s. Current playback continues without interruption.", t.label, itemLabel, optClause)
	case "PlayLast":
		t.out.Status = "queued_last"
		t.out.Summary = fmt.Sprintf("Appended to end of queue on %s: %s%s. Current playback continues without interruption.", t.label, itemLabel, optClause)
	}
	if containerExpanded {
		t.out.Notes = append(t.out.Notes, "Container IDs expand server-side into playable child items; items lists the requested container entry.")
	}
	return nil, &t.out, nil
}

func handlePlaybackTransport(ctx context.Context, client jf.Client, t playbackSessionTarget, action string) (*mcp.CallToolResult, *jf.PlaybackCommandOutput, error) {
	if jf.ToMap(t.session["NowPlayingItem"]) == nil {
		return jf.ErrResult("Session %s is connected and idle with nothing playing, so '%s' cannot apply. Use jellyfin_sessions list to inspect active playback.", t.label, action), nil, nil
	}
	if err := client.PostNoContent(ctx, fmt.Sprintf("/Sessions/%s/Playing/%s", t.id, action), nil, nil); err != nil {
		return playbackWriteErr("Failed to send transport command", err, "Check playback state with jellyfin_sessions list before retrying."), nil, nil
	}
	activeDesc := sessionInterruptedSummary(t.session)
	t.out.Status = "relayed"
	if action == "Stop" {
		t.out.InterruptedItem = activeDesc
		t.out.Summary = fmt.Sprintf("Sent Stop to %s, stopping %s. Jellyfin retains any reported resume position.", t.label, activeDesc)
	} else {
		t.out.Summary = fmt.Sprintf("Sent %s to %s (%s).", action, t.label, activeDesc)
	}
	return nil, &t.out, nil
}

func handlePlaybackSeek(ctx context.Context, client jf.Client, t playbackSessionTarget, args jf.PlaybackInput, v validatedPlaybackArgs) (*mcp.CallToolResult, *jf.PlaybackCommandOutput, error) {
	np := jf.ToMap(t.session["NowPlayingItem"])
	if np == nil {
		return jf.ErrResult("Session %s is connected and idle with nothing playing, so Seek cannot apply. Use jellyfin_sessions list to inspect active playback.", t.label), nil, nil
	}
	ps := jf.ToMap(t.session["PlayState"])
	if ps != nil {
		if rawCanSeek, hasCanSeek := ps["CanSeek"]; hasCanSeek && rawCanSeek != nil && !jf.GetBool(ps, "CanSeek") {
			return jf.ErrResult("Session %s is playing an unseekable stream ('%s', can_seek is false), so Seek cannot apply.", t.label, jf.GetString(np, "Name")), nil, nil
		}
	}
	var targetTicks int64
	if v.seekTicks != nil {
		targetTicks = *v.seekTicks
	} else if args.OffsetSeconds != nil {
		curTicks := int64(0)
		if ps != nil {
			curTicks = jf.GetInt64(ps, "PositionTicks")
		}
		targetTicks = max(0, curTicks+(*args.OffsetSeconds*jf.TicksPerSecond))
	}
	if rt := jf.GetInt64(np, "RunTimeTicks"); rt > 0 && targetTicks > rt {
		if args.OffsetSeconds != nil {
			targetTicks = rt
		} else {
			return jf.ErrResult("Target seek position %s (%d ticks) exceeds runtime %s (%d ticks) for '%s'.", jf.FormatClockTicks(targetTicks), targetTicks, jf.FormatClockTicks(rt), rt, jf.GetString(np, "Name")), nil, nil
		}
	}
	params := url.Values{"seekPositionTicks": {strconv.FormatInt(targetTicks, 10)}}
	if err := client.PostNoContent(ctx, fmt.Sprintf("/Sessions/%s/Playing/Seek", t.id), params, nil); err != nil {
		return playbackWriteErr("Failed to seek", err, "Check playback position with jellyfin_sessions list before retrying."), nil, nil
	}
	posClock := jf.FormatClockTicks(targetTicks)
	t.out.Status = "relayed"
	t.out.Position = posClock
	t.out.SeekTicks = &targetTicks
	t.out.Summary = fmt.Sprintf("Sent Seek to %s (%d ticks) on %s for '%s'.", posClock, targetTicks, t.label, jf.GetString(np, "Name"))
	return nil, &t.out, nil
}

func postSystemCommand(ctx context.Context, client jf.Client, t playbackSessionTarget, action, errPrefix, retryHint string) *mcp.CallToolResult {
	if cmdErr := checkSupportedCommand(t.session, action); cmdErr != nil {
		return cmdErr
	}
	if err := client.PostNoContent(ctx, fmt.Sprintf("/Sessions/%s/System/%s", t.id, action), nil, nil); err != nil {
		return playbackWriteErr(errPrefix, err, retryHint)
	}
	return nil
}

func postGeneralCommand(ctx context.Context, client jf.Client, sessionID, name string, args map[string]string, errPrefix, retryHint string) *mcp.CallToolResult {
	body := map[string]any{"Name": name, "Arguments": args}
	if err := client.PostNoContent(ctx, fmt.Sprintf("/Sessions/%s/Command", sessionID), nil, body); err != nil {
		return playbackWriteErr(errPrefix, err, retryHint)
	}
	return nil
}

func handlePlaybackMute(ctx context.Context, client jf.Client, t playbackSessionTarget, action string) (*mcp.CallToolResult, *jf.PlaybackCommandOutput, error) {
	if errRes := postSystemCommand(ctx, client, t, action, "Failed to send mute command", "Check mute state with jellyfin_sessions list before retrying."); errRes != nil {
		return errRes, nil, nil
	}
	prevVol, prevMuted := extractPriorAudioState(t.session)
	t.out.Status = "relayed"
	t.out.PreviousVolume = prevVol
	t.out.PreviousMuted = prevMuted
	if prevMuted != nil {
		t.out.Summary = fmt.Sprintf("Sent %s to %s (was muted: %t).", action, t.label, *prevMuted)
	} else {
		t.out.Summary = fmt.Sprintf("Sent %s to %s (prior mute state not reported).", action, t.label)
	}
	return nil, &t.out, nil
}

func handlePlaybackVolumeStep(ctx context.Context, client jf.Client, t playbackSessionTarget, action string) (*mcp.CallToolResult, *jf.PlaybackCommandOutput, error) {
	if errRes := postSystemCommand(ctx, client, t, action, "Failed to adjust volume", "Check volume with jellyfin_sessions list before retrying."); errRes != nil {
		return errRes, nil, nil
	}
	prevVol, prevMuted := extractPriorAudioState(t.session)
	t.out.Status = "relayed"
	t.out.PreviousVolume = prevVol
	t.out.PreviousMuted = prevMuted
	if prevVol != nil {
		t.out.Summary = fmt.Sprintf("Sent %s to %s (was %d; client app volume only).", action, t.label, *prevVol)
	} else {
		t.out.Summary = fmt.Sprintf("Sent %s to %s (previous volume not reported; client app volume only).", action, t.label)
	}
	return nil, &t.out, nil
}

func handlePlaybackSetVolume(ctx context.Context, client jf.Client, t playbackSessionTarget, vol int) (*mcp.CallToolResult, *jf.PlaybackCommandOutput, error) {
	if cmdErr := checkSupportedCommand(t.session, "SetVolume"); cmdErr != nil {
		return cmdErr, nil, nil
	}
	// The System/{command} route builds its command from the route alone and
	// cannot carry a level, so the volume travels as a GeneralCommand argument.
	if errRes := postGeneralCommand(ctx, client, t.id, "SetVolume", map[string]string{"Volume": strconv.Itoa(vol)}, "Failed to set volume", "Check volume with jellyfin_sessions list before retrying."); errRes != nil {
		return errRes, nil, nil
	}
	prevVol, prevMuted := extractPriorAudioState(t.session)
	t.out.Status = "relayed"
	t.out.Volume = &vol
	t.out.PreviousVolume = prevVol
	t.out.PreviousMuted = prevMuted
	if prevVol != nil && prevMuted != nil {
		t.out.Summary = fmt.Sprintf("Sent SetVolume %d to %s (was %d, muted: %t; client app volume only).", vol, t.label, *prevVol, *prevMuted)
	} else if prevVol != nil {
		t.out.Summary = fmt.Sprintf("Sent SetVolume %d to %s (was %d; client app volume only).", vol, t.label, *prevVol)
	} else {
		t.out.Summary = fmt.Sprintf("Sent SetVolume %d to %s (previous volume not reported; client app volume only).", vol, t.label)
	}
	return nil, &t.out, nil
}

func handlePlaybackSetAudioStream(ctx context.Context, client jf.Client, t playbackSessionTarget, audioIdx int) (*mcp.CallToolResult, *jf.PlaybackCommandOutput, error) {
	if cmdErr := checkSupportedCommand(t.session, "SetAudioStreamIndex"); cmdErr != nil {
		return cmdErr, nil, nil
	}
	np := jf.ToMap(t.session["NowPlayingItem"])
	if np == nil {
		return jf.ErrResult("Session %s is connected and idle with nothing playing, so SetAudioStreamIndex cannot apply.", t.label), nil, nil
	}
	if errRes := postGeneralCommand(ctx, client, t.id, "SetAudioStreamIndex", map[string]string{"Index": strconv.Itoa(audioIdx)}, "Failed to set audio stream", "Check active streams with jellyfin_sessions list before retrying."); errRes != nil {
		return errRes, nil, nil
	}
	t.out.Status = "relayed"
	t.out.Summary = fmt.Sprintf("Sent SetAudioStreamIndex %d to %s for '%s'.", audioIdx, t.label, jf.GetString(np, "Name"))
	return nil, &t.out, nil
}

func handlePlaybackSetSubtitleStream(ctx context.Context, client jf.Client, t playbackSessionTarget, subIdx int) (*mcp.CallToolResult, *jf.PlaybackCommandOutput, error) {
	if cmdErr := checkSupportedCommand(t.session, "SetSubtitleStreamIndex"); cmdErr != nil {
		return cmdErr, nil, nil
	}
	np := jf.ToMap(t.session["NowPlayingItem"])
	if np == nil {
		return jf.ErrResult("Session %s is connected and idle with nothing playing, so SetSubtitleStreamIndex cannot apply.", t.label), nil, nil
	}
	if errRes := postGeneralCommand(ctx, client, t.id, "SetSubtitleStreamIndex", map[string]string{"Index": strconv.Itoa(subIdx)}, "Failed to set subtitle stream", "Check active streams with jellyfin_sessions list before retrying."); errRes != nil {
		return errRes, nil, nil
	}
	t.out.Status = "relayed"
	if subIdx == -1 {
		t.out.Summary = fmt.Sprintf("Sent SetSubtitleStreamIndex -1 (subtitles off) to %s for '%s'.", t.label, jf.GetString(np, "Name"))
	} else {
		t.out.Summary = fmt.Sprintf("Sent SetSubtitleStreamIndex %d to %s for '%s'.", subIdx, t.label, jf.GetString(np, "Name"))
	}
	return nil, &t.out, nil
}

func handlePlaybackSetBitrate(ctx context.Context, client jf.Client, t playbackSessionTarget, bitrate int64) (*mcp.CallToolResult, *jf.PlaybackCommandOutput, error) {
	if cmdErr := checkSupportedCommand(t.session, "SetMaxStreamingBitrate"); cmdErr != nil {
		return cmdErr, nil, nil
	}
	if errRes := postGeneralCommand(ctx, client, t.id, "SetMaxStreamingBitrate", map[string]string{"MaxStreamingBitrate": strconv.FormatInt(bitrate, 10)}, "Failed to set max streaming bitrate", "Check session capabilities with jellyfin_sessions list before retrying."); errRes != nil {
		return errRes, nil, nil
	}
	t.out.Status = "relayed"
	t.out.Summary = fmt.Sprintf("Sent SetMaxStreamingBitrate (%d bps) to %s.", bitrate, t.label)
	return nil, &t.out, nil
}

func handlePlaybackSendMessage(ctx context.Context, client jf.Client, t playbackSessionTarget, args jf.PlaybackInput, v validatedPlaybackArgs) (*mcp.CallToolResult, *jf.PlaybackCommandOutput, error) {
	if cmdErr := checkSupportedCommand(t.session, "DisplayMessage", "SendMessage"); cmdErr != nil {
		return cmdErr, nil, nil
	}
	body := map[string]any{"Text": v.trimmedMsg}
	if v.trimmedHeader != "" {
		body["Header"] = v.trimmedHeader
	}
	if args.TimeoutMs != nil {
		body["TimeoutMs"] = *args.TimeoutMs
	}
	if err := client.PostNoContent(ctx, fmt.Sprintf("/Sessions/%s/Message", t.id), nil, body); err != nil {
		return playbackWriteErr("Failed to send message", err, "Check with the viewer before sending a duplicate message."), nil, nil
	}
	t.out.Status = "relayed"
	var msgMeta []string
	if v.trimmedHeader != "" {
		msgMeta = append(msgMeta, fmt.Sprintf("header %q", v.trimmedHeader))
	}
	if args.TimeoutMs != nil {
		msgMeta = append(msgMeta, fmt.Sprintf("timeout %d ms", *args.TimeoutMs))
	}
	if len(msgMeta) > 0 {
		t.out.Summary = fmt.Sprintf("Sent message (%s) to %s.", strings.Join(msgMeta, ", "), t.label)
	} else {
		t.out.Summary = fmt.Sprintf("Sent plain-text message to %s.", t.label)
	}
	t.out.Notes = []string{"Jellyfin provides no delivery or read receipt and no command to dismiss an on-screen message; set timeout_ms at send time for auto-hide."}
	return nil, &t.out, nil
}

func handlePlaybackSystemUI(ctx context.Context, client jf.Client, t playbackSessionTarget, action string) (*mcp.CallToolResult, *jf.PlaybackCommandOutput, error) {
	if errRes := postSystemCommand(ctx, client, t, action, "Failed to send UI command", "Check session state with jellyfin_sessions list before retrying."); errRes != nil {
		return errRes, nil, nil
	}
	t.out.Status = "relayed"
	if action == "GoHome" {
		if intr := sessionInterruptedSummary(t.session); intr != "" {
			t.out.InterruptedItem = intr
			t.out.Summary = fmt.Sprintf("Sent GoHome to %s while %s was active (may leave or stop playback depending on client).", t.label, intr)
			return nil, &t.out, nil
		}
	}
	t.out.Summary = fmt.Sprintf("Sent %s to %s.", action, t.label)
	return nil, &t.out, nil
}

func handlePlaybackDisplayContent(ctx context.Context, client jf.Client, t playbackSessionTarget, targetItem string) (*mcp.CallToolResult, *jf.PlaybackCommandOutput, error) {
	if cmdErr := checkSupportedCommand(t.session, "DisplayContent"); cmdErr != nil {
		return cmdErr, nil, nil
	}
	// Query /Items/{id} under the target session's user so restricted items
	// cannot be probed or opened across accounts; fall back to the MCP user
	// when a session reports no UserId.
	userID := strings.TrimSpace(jf.GetString(t.session, "UserId"))
	if userID == "" {
		var err error
		userID, err = client.GetUserID(ctx)
		if err != nil {
			return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
		}
	}
	var item map[string]any
	if err := client.Get(ctx, fmt.Sprintf("/Items/%s", jf.SanitizeID(targetItem)), url.Values{"UserId": {userID}}, &item); err != nil {
		return apiErrWithHint("Pass a valid 32-hex item ID accessible to the session's user (use jellyfin_search if find-media is enabled).", fmt.Sprintf("look up item '%s'", targetItem), err), nil, nil
	}
	canonicalID := strings.TrimSpace(jf.GetString(item, "Id"))
	if canonicalID == "" {
		canonicalID = targetItem
	}
	itemName := jf.GetString(item, "Name")
	itemType := jf.GetString(item, "Type")
	params := url.Values{"itemType": {itemType}, "itemId": {canonicalID}, "itemName": {itemName}}
	if err := client.PostNoContent(ctx, fmt.Sprintf("/Sessions/%s/Viewing", t.id), params, nil); err != nil {
		return playbackWriteErr("Failed to display content", err, "Check session state with jellyfin_sessions list before retrying."), nil, nil
	}
	t.out.Status = "relayed"
	t.out.Items = []jf.PlaybackItemSummary{{
		ID:         canonicalID,
		Name:       itemName,
		Type:       itemType,
		SeriesName: jf.GetString(item, "SeriesName"),
	}}
	t.out.Summary = fmt.Sprintf("Sent DisplayContent for '%s' (%s) to %s (opens details screen without starting playback).", itemName, itemType, t.label)
	return nil, &t.out, nil
}

type validatedPlaybackArgs struct {
	resolvedIDs   []string
	targetItem    string
	trimmedMsg    string
	trimmedHeader string
	mediaSourceID string
	startTicks    *int64
	seekTicks     *int64
}

// parseClockPositionTicks parses "h:mm:ss", "m:ss", "123s", or non-negative
// numeric seconds into 100-ns Jellyfin ticks.
func parseClockPositionTicks(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("empty position")
	}
	if strings.Contains(s, ":") {
		parts := strings.Split(s, ":")
		if len(parts) < 2 || len(parts) > 3 {
			return 0, fmt.Errorf("expected 'h:mm:ss', 'm:ss', or non-negative seconds")
		}
		var totalSec float64
		for i, p := range parts {
			p = strings.TrimSpace(p)
			if p == "" || strings.HasPrefix(p, "-") || strings.HasPrefix(p, "+") {
				return 0, fmt.Errorf("invalid time segment %q", p)
			}
			if i < len(parts)-1 {
				seg, err := strconv.ParseInt(p, 10, 64)
				if err != nil || seg < 0 || (i > 0 && seg >= 60) {
					return 0, fmt.Errorf("invalid time segment %q", p)
				}
				totalSec = totalSec*60 + float64(seg)
			} else {
				sec, err := strconv.ParseFloat(p, 64)
				if err != nil || sec < 0 || sec >= 60 {
					return 0, fmt.Errorf("invalid seconds segment %q", p)
				}
				totalSec = totalSec*60 + sec
			}
		}
		return int64(totalSec * float64(jf.TicksPerSecond)), nil
	}
	trimmedSec := strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(s, "s"), "S"))
	if strings.HasPrefix(trimmedSec, "-") {
		return 0, fmt.Errorf("position cannot be negative (use offset_seconds for relative backward seeks)")
	}
	sec, err := strconv.ParseFloat(trimmedSec, 64)
	if err != nil || sec < 0 {
		return 0, fmt.Errorf("expected 'h:mm:ss', 'm:ss', or non-negative seconds")
	}
	return int64(sec * float64(jf.TicksPerSecond)), nil
}

type playbackFieldGroup uint16

const (
	pfItems playbackFieldGroup = 1 << iota
	pfPlayOpts
	pfPosition
	pfSeekOpts
	pfVolume
	pfMessage
	pfBitrate
	pfAudioIdx
	pfSubIdx
)

type playbackCommandRule struct {
	allowed  playbackFieldGroup
	validate func(args jf.PlaybackInput, sessNote string, out *validatedPlaybackArgs) *mcp.CallToolResult
}

var (
	playCmdRule     = playbackCommandRule{allowed: pfItems | pfPlayOpts | pfPosition | pfAudioIdx | pfSubIdx, validate: validatePlayCommand}
	noArgCmdRule    = playbackCommandRule{}
	playbackCmdSpec = map[string]playbackCommandRule{
		"PlayNow":                playCmdRule,
		"PlayNext":               playCmdRule,
		"PlayLast":               playCmdRule,
		"PlayShuffle":            playCmdRule,
		"PlayInstantMix":         playCmdRule,
		"DisplayContent":         {allowed: pfItems, validate: validateDisplayContentCommand},
		"Seek":                   {allowed: pfPosition | pfSeekOpts, validate: validateSeekCommand},
		"SetVolume":              {allowed: pfVolume, validate: validateSetVolumeCommand},
		"SetAudioStreamIndex":    {allowed: pfAudioIdx, validate: validateSetAudioStreamCommand},
		"SetSubtitleStreamIndex": {allowed: pfSubIdx, validate: validateSetSubtitleStreamCommand},
		"SetMaxStreamingBitrate": {allowed: pfBitrate, validate: validateSetBitrateCommand},
		"SendMessage":            {allowed: pfMessage, validate: validateSendMessageCommand},
		"Pause":                  noArgCmdRule,
		"Unpause":                noArgCmdRule,
		"PlayPause":              noArgCmdRule,
		"Stop":                   noArgCmdRule,
		"NextTrack":              noArgCmdRule,
		"PreviousTrack":          noArgCmdRule,
		"Rewind":                 noArgCmdRule,
		"FastForward":            noArgCmdRule,
		"Mute":                   noArgCmdRule,
		"Unmute":                 noArgCmdRule,
		"ToggleMute":             noArgCmdRule,
		"VolumeUp":               noArgCmdRule,
		"VolumeDown":             noArgCmdRule,
		"GoHome":                 noArgCmdRule,
		"GoToSettings":           noArgCmdRule,
		"ChannelUp":              noArgCmdRule,
		"ChannelDown":            noArgCmdRule,
	}
)

func presentPlaybackFields(args jf.PlaybackInput) playbackFieldGroup {
	var mask playbackFieldGroup
	if len(args.ItemIDs) > 0 || strings.TrimSpace(args.ItemID) != "" {
		mask |= pfItems
	}
	if args.StartIndex != nil || args.StartPositionTicks != nil || strings.TrimSpace(args.MediaSourceID) != "" {
		mask |= pfPlayOpts
	}
	if strings.TrimSpace(args.Position) != "" {
		mask |= pfPosition
	}
	if args.SeekTicks != nil || args.OffsetSeconds != nil {
		mask |= pfSeekOpts
	}
	if args.Volume != nil {
		mask |= pfVolume
	}
	if strings.TrimSpace(args.Message) != "" || strings.TrimSpace(args.Header) != "" || args.TimeoutMs != nil {
		mask |= pfMessage
	}
	if args.MaxStreamingBitrate != nil {
		mask |= pfBitrate
	}
	if args.AudioStreamIndex != nil {
		mask |= pfAudioIdx
	}
	if args.SubtitleStreamIndex != nil {
		mask |= pfSubIdx
	}
	return mask
}

func validatePlaybackParams(args jf.PlaybackInput) (validatedPlaybackArgs, *mcp.CallToolResult) {
	var out validatedPlaybackArgs
	rule, ok := playbackCmdSpec[args.Action]
	if !ok {
		return out, MultiActionCatalogs["jellyfin_playback"].InvalidActionErr(args.Action)
	}
	sessNote := ""
	if s := strings.TrimSpace(args.SessionID); s != "" {
		sessNote = fmt.Sprintf(" (session_id '%s' was not checked yet; verify active sessions with jellyfin_sessions list)", s)
	}
	if rule.validate != nil {
		if errRes := rule.validate(args, sessNote, &out); errRes != nil {
			return out, errRes
		}
	}
	if errRes := rejectPlaybackStrayFields(args.Action, presentPlaybackFields(args)&^rule.allowed); errRes != nil {
		return out, errRes
	}
	return out, nil
}

func validatePlayCommand(args jf.PlaybackInput, sessNote string, out *validatedPlaybackArgs) *mcp.CallToolResult {
	rawItemID := strings.TrimSpace(args.ItemID)
	rawPos := strings.TrimSpace(args.Position)
	if len(args.ItemIDs) > 0 && rawItemID != "" {
		return jf.ErrResult("Conflicting parameters for %s: pass either item_ids or item_id, not both%s.", args.Action, sessNote)
	}
	ids := jf.SplitIDs(args.ItemIDs)
	if len(ids) == 0 && rawItemID != "" {
		ids = jf.SplitIDs([]string{rawItemID})
	}
	if len(ids) == 0 {
		return jf.ErrResult("item_ids (or item_id) is required for %s. Provide at least one 32-hex item ID (use jellyfin_search or jellyfin_browse if find-media is enabled)%s.", args.Action, sessNote)
	}
	if len(ids) > jf.MaxBatchItems {
		return jf.ErrResult("Too many items in one %s call (%d given; maximum %d per batch)%s.", args.Action, len(ids), jf.MaxBatchItems, sessNote)
	}
	if args.StartIndex != nil && (*args.StartIndex < 0 || *args.StartIndex >= len(ids)) {
		return jf.ErrResult("start_index must be between 0 and %d for %d item(s), got %d%s.", len(ids)-1, len(ids), *args.StartIndex, sessNote)
	}
	if args.StartPositionTicks != nil && rawPos != "" {
		return jf.ErrResult("Conflicting start position parameters for %s: pass either start_position_ticks or position, not both%s.", args.Action, sessNote)
	}
	if args.StartPositionTicks != nil {
		if *args.StartPositionTicks < 0 {
			return jf.ErrResult("start_position_ticks must be 0 or greater, got %d.", *args.StartPositionTicks)
		}
		out.startTicks = args.StartPositionTicks
	} else if rawPos != "" {
		ticks, err := parseClockPositionTicks(rawPos)
		if err != nil {
			return jf.ErrResult("Invalid position %q for %s: %v.", args.Position, args.Action, err)
		}
		out.startTicks = &ticks
	}
	if args.AudioStreamIndex != nil && *args.AudioStreamIndex < 0 {
		return jf.ErrResult("audio_stream_index must be 0 or greater, got %d.", *args.AudioStreamIndex)
	}
	if args.SubtitleStreamIndex != nil && *args.SubtitleStreamIndex < -1 {
		return jf.ErrResult("subtitle_stream_index must be -1 (off) or 0 or greater, got %d.", *args.SubtitleStreamIndex)
	}
	out.resolvedIDs = ids
	out.mediaSourceID = strings.TrimSpace(args.MediaSourceID)
	return nil
}

func validateDisplayContentCommand(args jf.PlaybackInput, sessNote string, out *validatedPlaybackArgs) *mcp.CallToolResult {
	rawItemID := strings.TrimSpace(args.ItemID)
	if len(args.ItemIDs) > 0 && rawItemID != "" {
		return jf.ErrResult("Conflicting parameters: DisplayContent accepts a single item_id; do not pass both item_id and item_ids%s.", sessNote)
	}
	listIDs := jf.SplitIDs(args.ItemIDs)
	if len(listIDs) > 1 {
		return jf.ErrResult("DisplayContent accepts a single item_id (got %d items in item_ids); pass one item ID in item_id%s.", len(listIDs), sessNote)
	}
	targetItem := rawItemID
	if targetItem == "" && len(listIDs) == 1 {
		targetItem = listIDs[0]
	}
	if targetItem == "" {
		return jf.ErrResult("item_id is required for DisplayContent. Pass a 32-hex item ID (use jellyfin_search if find-media is enabled)%s.", sessNote)
	}
	out.targetItem = targetItem
	return nil
}

func validateSeekCommand(args jf.PlaybackInput, _ string, out *validatedPlaybackArgs) *mcp.CallToolResult {
	rawPos := strings.TrimSpace(args.Position)
	modes := 0
	if args.SeekTicks != nil {
		modes++
	}
	if rawPos != "" {
		modes++
	}
	if args.OffsetSeconds != nil {
		modes++
	}
	if modes == 0 {
		return jf.ErrResult("Seek requires one target parameter: position ('h:mm:ss' or seconds), offset_seconds (+/- relative seconds), or seek_position_ticks (10,000,000 ticks is 1 second).")
	}
	if modes > 1 {
		return jf.ErrResult("Conflicting parameters for Seek: pass only one of position, offset_seconds, or seek_position_ticks.")
	}
	if args.SeekTicks != nil {
		if *args.SeekTicks < 0 {
			return jf.ErrResult("seek_position_ticks must be 0 or greater, got %d.", *args.SeekTicks)
		}
		out.seekTicks = args.SeekTicks
	} else if rawPos != "" {
		ticks, err := parseClockPositionTicks(rawPos)
		if err != nil {
			return jf.ErrResult("Invalid position %q for Seek: %v.", args.Position, err)
		}
		out.seekTicks = &ticks
	}
	return nil
}

func validateSetVolumeCommand(args jf.PlaybackInput, _ string, _ *validatedPlaybackArgs) *mcp.CallToolResult {
	if args.Volume == nil {
		return jf.ErrResult("volume (0-100) is required for SetVolume.")
	}
	if *args.Volume < 0 || *args.Volume > 100 {
		return jf.ErrResult("volume must be between 0 and 100, got %d.", *args.Volume)
	}
	return nil
}

func validateSetAudioStreamCommand(args jf.PlaybackInput, _ string, _ *validatedPlaybackArgs) *mcp.CallToolResult {
	if args.AudioStreamIndex == nil {
		return jf.ErrResult("audio_stream_index (0 or greater) is required for SetAudioStreamIndex.")
	}
	if *args.AudioStreamIndex < 0 {
		return jf.ErrResult("audio_stream_index must be 0 or greater, got %d.", *args.AudioStreamIndex)
	}
	return nil
}

func validateSetSubtitleStreamCommand(args jf.PlaybackInput, _ string, _ *validatedPlaybackArgs) *mcp.CallToolResult {
	if args.SubtitleStreamIndex == nil {
		return jf.ErrResult("subtitle_stream_index (-1 to turn subtitles off, or 0 or greater) is required for SetSubtitleStreamIndex.")
	}
	if *args.SubtitleStreamIndex < -1 {
		return jf.ErrResult("subtitle_stream_index must be -1 (off) or 0 or greater, got %d.", *args.SubtitleStreamIndex)
	}
	return nil
}

func validateSetBitrateCommand(args jf.PlaybackInput, _ string, _ *validatedPlaybackArgs) *mcp.CallToolResult {
	if args.MaxStreamingBitrate == nil {
		return jf.ErrResult("max_streaming_bitrate (bits per second, >= 1) is required for SetMaxStreamingBitrate.")
	}
	if *args.MaxStreamingBitrate < 1 {
		return jf.ErrResult("max_streaming_bitrate must be 1 or greater, got %d.", *args.MaxStreamingBitrate)
	}
	return nil
}

func validateSendMessageCommand(args jf.PlaybackInput, _ string, out *validatedPlaybackArgs) *mcp.CallToolResult {
	rawMsg := strings.TrimSpace(args.Message)
	rawHeader := strings.TrimSpace(args.Header)
	if rawMsg == "" {
		return jf.ErrResult("message text is required for SendMessage.")
	}
	if n := utf8.RuneCountInString(rawMsg); n > maxPlaybackMessageRunes {
		return jf.ErrResult("message exceeds maximum length of %d characters (got %d).", maxPlaybackMessageRunes, n)
	}
	if n := utf8.RuneCountInString(rawHeader); n > 200 {
		return jf.ErrResult("header exceeds maximum length of 200 characters (got %d).", n)
	}
	if args.TimeoutMs != nil && *args.TimeoutMs < 0 {
		return jf.ErrResult("timeout_ms must be 0 or greater, got %d.", *args.TimeoutMs)
	}
	out.trimmedMsg = rawMsg
	out.trimmedHeader = rawHeader
	return nil
}

func rejectPlaybackStrayFields(action string, unexpected playbackFieldGroup) *mcp.CallToolResult {
	if unexpected == 0 {
		return nil
	}
	var stray []string
	if unexpected&pfItems != 0 {
		stray = append(stray, "item_ids/item_id")
	}
	if unexpected&pfPlayOpts != 0 {
		stray = append(stray, "start_index/start_position_ticks/media_source_id")
	}
	if unexpected&(pfPosition|pfSeekOpts) != 0 {
		stray = append(stray, "position/offset_seconds/seek_position_ticks")
	}
	if unexpected&pfVolume != 0 {
		stray = append(stray, "volume")
	}
	if unexpected&pfMessage != 0 {
		stray = append(stray, "message/header/timeout_ms")
	}
	if unexpected&pfBitrate != 0 {
		stray = append(stray, "max_streaming_bitrate")
	}
	if unexpected&pfAudioIdx != 0 {
		stray = append(stray, "audio_stream_index")
	}
	if unexpected&pfSubIdx != 0 {
		stray = append(stray, "subtitle_stream_index")
	}
	return jf.ErrResult("Parameter(s) %s do not apply to action '%s'.", strings.Join(stray, ", "), action)
}

func resolvePlayableItems(ctx context.Context, client jf.Client, session map[string]any, ids []string) ([]jf.PlaybackItemSummary, bool, *mcp.CallToolResult) {
	userID := strings.TrimSpace(jf.GetString(session, "UserId"))
	if userID == "" {
		if uid, err := client.GetUserID(ctx); err == nil {
			userID = strings.TrimSpace(uid)
		}
	}
	params := url.Values{"Ids": {strings.Join(ids, ",")}}
	if userID != "" {
		params.Set("UserId", userID)
	}
	var resp map[string]any
	if err := client.Get(ctx, "/Items", params, &resp); err != nil {
		return nil, false, apiErrWithHint("Pass valid 32-hex item IDs (use jellyfin_search or jellyfin_browse if find-media is enabled).", "verify item IDs", err)
	}
	if resp == nil {
		fallback := make([]jf.PlaybackItemSummary, 0, len(ids))
		for _, id := range ids {
			fallback = append(fallback, jf.PlaybackItemSummary{ID: id})
		}
		return fallback, false, nil
	}
	byID := make(map[string]map[string]any)
	for _, raw := range jf.ToSlice(resp["Items"]) {
		if m := jf.ToMap(raw); m != nil {
			id := strings.TrimSpace(jf.GetString(m, "Id"))
			if id != "" {
				byID[id] = m
				byID[jf.NormalizeID(id)] = m
			}
		}
	}
	out := make([]jf.PlaybackItemSummary, 0, len(ids))
	var missing []string
	containerExpanded := false
	for _, id := range ids {
		m, ok := byID[id]
		if !ok {
			m, ok = byID[jf.NormalizeID(id)]
		}
		if !ok {
			missing = append(missing, id)
			continue
		}
		canonicalID := strings.TrimSpace(jf.GetString(m, "Id"))
		if canonicalID == "" {
			canonicalID = id
		}
		itemType := jf.GetString(m, "Type")
		if jf.GetBool(m, "IsFolder") || isExpandablePlaybackContainer(itemType) {
			containerExpanded = true
		}
		out = append(out, jf.PlaybackItemSummary{
			ID:         canonicalID,
			Name:       jf.GetString(m, "Name"),
			Type:       itemType,
			SeriesName: jf.GetString(m, "SeriesName"),
		})
	}
	if len(missing) > 0 {
		return nil, false, jf.ErrResultWithHint("Pass valid 32-hex Jellyfin item IDs (not titles; use jellyfin_search or jellyfin_browse if find-media is enabled).", "Unknown or inaccessible item ID(s): %s.", strings.Join(missing, ", "))
	}
	return out, containerExpanded, nil
}

func isExpandablePlaybackContainer(itemType string) bool {
	switch itemType {
	case "Series", "Season", "MusicAlbum", "Playlist", "BoxSet", "Folder", "CollectionFolder", "UserView", "MusicArtist", "MusicGenre", "Genre", "Studio", "Person":
		return true
	default:
		return false
	}
}

func playbackWriteErr(failedPrefix string, err error, checkBeforeRetry string) *mcp.CallToolResult {
	var apiErr *jf.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusForbidden {
		return jf.ErrResultWithHint("Turn on 'Allow remote control of other users' and 'Allow remote control of shared devices' in the caller's Jellyfin user policy, or target one of the caller's own sessions.", "%s: %v", failedPrefix, err)
	}
	return jf.WriteErrResult(failedPrefix, err, checkBeforeRetry)
}

func newPlaybackOutput(action string, session map[string]any) jf.PlaybackCommandOutput {
	return jf.PlaybackCommandOutput{
		Action:     action,
		SessionID:  jf.GetString(session, "Id"),
		DeviceName: jf.GetString(session, "DeviceName"),
		Client:     jf.GetString(session, "Client"),
		User:       jf.GetString(session, "UserName"),
	}
}

func formatPlaybackItemList(items []jf.PlaybackItemSummary) string {
	if len(items) == 0 {
		return "0 items"
	}
	labels := make([]string, 0, min(len(items), 3))
	for i := 0; i < len(items) && i < 3; i++ {
		it := items[i]
		name := strings.TrimSpace(it.Name)
		if name == "" {
			labels = append(labels, it.ID)
			continue
		}
		if it.SeriesName != "" {
			name = it.SeriesName + " - " + name
		}
		if it.Type != "" {
			labels = append(labels, fmt.Sprintf("'%s' (%s)", name, it.Type))
		} else {
			labels = append(labels, fmt.Sprintf("'%s'", name))
		}
	}
	if len(items) > 3 {
		return fmt.Sprintf("%s and %d more (%d total)", strings.Join(labels, ", "), len(items)-3, len(items))
	}
	return strings.Join(labels, ", ")
}
