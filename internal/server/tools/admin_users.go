package tools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

func RegisterAdminUserTools(server *mcp.Server, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool) {
	if ok, ro, annot := toolMode(enabled, "jellyfin_users", AnnotDestructive, AnnotReadOnly); ok {
		userActions := MultiActionCatalogs["jellyfin_users"]
		schema := jf.WithEnums[jf.UsersInput](map[string][]any{
			"action": userActions.AllEnum(),
		})
		desc := "Manage Jellyfin users and Quick Connect (--disable-destructive refuses delete, rename, update_policy, update_password, update_config, and qc_authorize; state refusals up front without extra reads): list (id, name, is_admin, is_disabled, is_hidden, last_activity, last_login), get (libraries, download/remote/Live TV/transcoding flags, parental limits, schedules, auth provider, preferences), create (never create+delete to rename), rename (in place, keeps ID/history), delete, update_policy (is_admin, is_disabled, enable_all_folders, enabled_folder_ids, or PascalCase policy), update_password (password, current_password, or reset_password=true), update_config (ISO 639-2 languages or config), qc_status, qc_authorize (6-digit device code; client UI: User menu -> Quick Connect), qc_initiate (this client; server toggle QuickConnectAvailable is in jellyfin_server update_config_section key='root'). Jellyfin has no account-expiry or reset-all-preferences API."
		if ro {
			schema = jf.WithEnumsFiltered[jf.UsersInput](map[string][]any{"action": userActions.ReadOnlyEnum()}, []string{"action", "user_id"})
			desc = "Read Jellyfin user accounts and Quick Connect status: list (id, name, is_admin, is_disabled, is_hidden [off login screen], last_activity, last_login), get (library names, download/remote/Live TV/transcoding flags, parental limits, access schedules, auth provider, preferences), or qc_status (server toggle QuickConnectAvailable lives in jellyfin_server action=get_config). Write actions require the admin-server toolset."
		}
		mcp.AddTool(server, &mcp.Tool{
			Name:        "jellyfin_users",
			Title:       "User Management",
			InputSchema: schema,
			Description: desc,
			Annotations: annot,
		}, func(ctx context.Context, req *mcp.CallToolRequest, args jf.UsersInput) (*mcp.CallToolResult, any, error) {
			if ro {
				if res := userActions.RequireReadOnly(args.Action); res != nil {
					return res, nil, nil
				}
			}
			args.EnabledFolderIDs = jf.SplitIDs(args.EnabledFolderIDs)
			switch args.Action {
			case "list":
				return handleUsersList(ctx, client, args)
			case "get":
				return handleUsersGet(ctx, client, args)
			case "create":
				return handleUsersCreate(ctx, client, args)
			case "rename":
				return handleUsersRename(ctx, req, client, args)
			case "delete":
				return handleUsersDelete(ctx, req, client, args)
			case "update_policy":
				return handleUsersUpdatePolicy(ctx, req, client, args)
			case "update_password":
				return handleUsersUpdatePassword(ctx, req, client, args)
			case "update_config":
				return handleUsersUpdateConfig(ctx, req, client, args)
			case "qc_status":
				return handleUsersQuickConnectStatus(ctx, client, args)
			case "qc_initiate":
				return handleUsersQuickConnectInitiate(ctx, client, args)
			case "qc_authorize":
				return handleUsersQuickConnectAuthorize(ctx, req, client, args)
			default:
				return userActions.InvalidActionErr(args.Action), nil, nil
			}
		})
	}
}

func handleUsersList(ctx context.Context, client jf.Client, args jf.UsersInput) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(args.UserID) != "" {
		return jf.ErrResult("user_id is not supported for list (use action=get with user_id to inspect one user)."), nil, nil
	}
	if res := checkUsersStrayParams(args); res != nil {
		return res, nil, nil
	}
	var users []map[string]any
	if err := client.Get(ctx, "/Users", nil, &users); err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	items := make([]map[string]any, 0, len(users))
	admins, disabled, hidden := 0, 0, 0
	for _, u := range users {
		s := jf.ExtractUserSummary(u)
		if b, _ := s["is_admin"].(bool); b {
			admins++
		}
		if b, _ := s["is_disabled"].(bool); b {
			disabled++
		}
		if b, _ := s["is_hidden"].(bool); b {
			hidden++
		}
		items = append(items, s)
	}
	return jf.TextResult(fmt.Sprintf("Users (%d; %d administrators, %d disabled, %d hidden):\n\n%s", len(items), admins, disabled, hidden, jf.FormatJSON(items))), nil, nil
}

func handleUsersGet(ctx context.Context, client jf.Client, args jf.UsersInput) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(args.UserID) == "" {
		return missingUserIDErr(ctx, client, args.Username, "user_id is required: pass a username or user ID"), nil, nil
	}
	if res := checkUsersStrayParams(args); res != nil {
		return res, nil, nil
	}
	_, _, user, err := jf.ResolveUser(ctx, client, args.UserID)
	if err != nil {
		return jf.ResolveErrResult(err), nil, nil
	}
	detailed := jf.ExtractDetailedUser(user)
	if authID, _ := detailed["authentication_provider_id"].(string); authID != "" {
		var providers []map[string]any
		if err := client.Get(ctx, "/Auth/Providers", nil, &providers); err == nil {
			for _, p := range providers {
				if jf.GetString(p, "Id") == authID {
					pName := jf.GetString(p, "Name")
					if pName == "Default" || strings.HasSuffix(authID, ".DefaultAuthenticationProvider") {
						detailed["authentication_provider"] = "Default (local Jellyfin password)"
					} else if pName != "" {
						detailed["authentication_provider"] = fmt.Sprintf("%s (%s)", pName, authID)
					}
					break
				}
			}
		}
	}
	allFolders, _ := detailed["enable_all_folders"].(bool)
	ids, hasIDs := detailed["enabled_folders"].([]string)
	if allFolders || (hasIDs && len(ids) > 0) {
		var libs []map[string]any
		if err := client.Get(ctx, "/Library/VirtualFolders", nil, &libs); err == nil && len(libs) > 0 {
			if allFolders {
				names := make([]string, 0, len(libs))
				for _, lib := range libs {
					if n := jf.GetString(lib, "Name"); n != "" {
						names = append(names, n)
					}
				}
				if len(names) > 0 {
					detailed["enabled_folder_names"] = names
				}
			} else {
				nameByID := make(map[string]string, len(libs)*2)
				for _, lib := range libs {
					id := jf.GetString(lib, "ItemId")
					name := jf.GetString(lib, "Name")
					if id != "" && name != "" {
						nameByID[id] = name
						nameByID[jf.NormalizeID(id)] = name
					}
				}
				names := make([]string, 0, len(ids))
				for _, id := range ids {
					if name := nameByID[id]; name != "" {
						names = append(names, name)
					} else if name := nameByID[jf.NormalizeID(id)]; name != "" {
						names = append(names, name)
					} else {
						names = append(names, fmt.Sprintf("(unknown library: %s)", id))
					}
				}
				detailed["enabled_folder_names"] = names
			}
		}
	}
	return jf.TextResult(jf.FormatJSON(detailed)), nil, nil
}

func handleUsersCreate(ctx context.Context, client jf.Client, args jf.UsersInput) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(args.UserID) != "" {
		return jf.ErrResult("user_id is not supported for create (pass username to create a new account); nothing changed."), nil, nil
	}
	if res := checkUsersStrayParams(args); res != nil {
		return res, nil, nil
	}
	username := strings.TrimSpace(args.Username)
	if username == "" {
		return jf.ErrResult("username is required to create a user; nothing changed."), nil, nil
	}
	body := map[string]any{"Name": username}
	if args.Password != "" {
		body["Password"] = args.Password
	}
	var result map[string]any
	if err := client.Post(ctx, "/Users/New", nil, body, &result); err != nil {
		return jf.WriteErrResult("Failed to create user", err, "Check 'list' to see whether the user exists before retrying."), nil, nil
	}
	if args.Password == "" {
		return jf.TextResult(fmt.Sprintf("User '%s' created (ID: %s) with no password set (anyone who can reach the server can sign in as '%s' until a password is set with update_password).", username, jf.GetString(result, "Id"), username)), nil, nil
	}
	return jf.TextResult(fmt.Sprintf("User '%s' created (ID: %s).", username, jf.GetString(result, "Id"))), nil, nil
}

func handleUsersRename(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.UsersInput) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(args.UserID) == "" {
		return missingUserIDErr(ctx, client, args.Username, "user_id is required for rename: pass the current username or user ID"), nil, nil
	}
	newName := strings.TrimSpace(args.NewName)
	if newName == "" {
		return jf.ErrResult("new_name is required for rename; nothing changed."), nil, nil
	}
	if res := checkUsersStrayParams(args); res != nil {
		return res, nil, nil
	}
	if res := jf.DestructiveDisabledError(ctx); res != nil {
		return res, nil, nil
	}
	uid, name, user, err := jf.ResolveUser(ctx, client, args.UserID)
	if err != nil {
		return jf.ResolveErrResult(err), nil, nil
	}
	if len(user) == 0 || user["Policy"] == nil {
		var fetched map[string]any
		if getErr := client.Get(ctx, "/Users/"+jf.SanitizeID(uid), nil, &fetched); getErr == nil && len(fetched) > 0 {
			user = fetched
			if n := jf.GetString(fetched, "Name"); n != "" {
				name = n
			}
		}
	}
	if len(user) == 0 || user["Policy"] == nil {
		return jf.ErrResult("Could not read complete UserDto for '%s'; refusing to post an incomplete user record on rename. Nothing changed.", args.UserID), nil, nil
	}
	if name == "" {
		name = uid
	}
	if name == newName {
		return jf.TextResult(fmt.Sprintf("User '%s' already has that username; nothing changed.", name)), nil, nil
	}
	var existingUsers []map[string]any
	if err := client.Get(ctx, "/Users", nil, &existingUsers); err == nil {
		for _, u := range existingUsers {
			otherID := jf.GetString(u, "Id")
			otherName := jf.GetString(u, "Name")
			if otherID != "" && jf.NormalizeID(otherID) != jf.NormalizeID(uid) && strings.EqualFold(otherName, newName) {
				return jf.ErrResult("Cannot rename '%s' to '%s': another user account ('%s') already uses that name. Nothing changed.", name, newName, otherName), nil, nil
			}
		}
	}
	if result := jf.DestructiveGate(ctx, req, args.Confirm, fmt.Sprintf("Rename user '%s' to '%s'? Their user ID (%s), watch history, favorites, playlists, and permissions stay intact, and they must sign in with '%s'.", name, newName, uid, newName)); result != nil {
		return result, nil, nil
	}
	updatedUser := jf.MergeConfig(user, map[string]any{"Id": uid, "Name": newName})
	if err := client.PostNoContent(ctx, "/Users", url.Values{"userId": {uid}}, updatedUser); err != nil {
		return jf.WriteErrResult("Failed to rename user", err, "Check 'list' to see the current username before retrying."), nil, nil
	}
	return jf.TextResult(fmt.Sprintf("User '%s' renamed to '%s' (ID: %s; watch history, favorites, playlists, and permissions preserved).", name, newName, uid)), nil, nil
}

func handleUsersDelete(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.UsersInput) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(args.UserID) == "" {
		return missingUserIDErr(ctx, client, args.Username, "user_id is required: pass the username or user ID to delete"), nil, nil
	}
	if res := checkUsersStrayParams(args); res != nil {
		return res, nil, nil
	}
	if res := jf.DestructiveDisabledError(ctx); res != nil {
		return res, nil, nil
	}
	uid, name, user, err := jf.ResolveUser(ctx, client, args.UserID)
	if err != nil {
		return jf.ResolveErrResult(err), nil, nil
	}
	if name == "" {
		name = uid
	}
	adminTag := ""
	if jf.GetBool(jf.ToMap(user["Policy"]), "IsAdministrator") {
		adminTag = " (administrator)"
	}
	if result := jf.DestructiveGate(ctx, req, args.Confirm, fmt.Sprintf("Delete user '%s'%s permanently? Their watch history, favorites, ratings, settings, and playlists are lost and cannot be restored.", name, adminTag)); result != nil {
		return result, nil, nil
	}
	endpoint := fmt.Sprintf("/Users/%s", jf.SanitizeID(uid))
	if err := client.Del(ctx, endpoint, nil); err != nil {
		return jf.WriteErrResult("Failed to delete user", err, "Check 'list' to see whether the user still exists before retrying."), nil, nil
	}
	return jf.TextResult(fmt.Sprintf("User '%s' deleted.", name)), nil, nil
}

func handleUsersUpdatePolicy(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.UsersInput) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(args.UserID) == "" {
		return missingUserIDErr(ctx, client, args.Username, "user_id is required: pass a username or user ID"), nil, nil
	}
	if args.Config != nil {
		return jf.ErrResult("%s", jf.RejectPolicyConfigArg(args.Config)), nil, nil
	}
	if res := checkUsersStrayParams(args); res != nil {
		return res, nil, nil
	}
	if args.IsAdmin == nil && args.IsDisabled == nil && args.EnableAllFolders == nil && len(args.EnabledFolderIDs) == 0 && args.Policy == nil {
		return jf.ErrResult("Provide at least one of is_admin, is_disabled, enable_all_folders, enabled_folder_ids, or policy (PascalCase UserPolicy object) for update_policy; nothing changed."), nil, nil
	}
	var rawPolicyPatch map[string]any
	if args.Policy != nil {
		var ok bool
		rawPolicyPatch, ok = jf.AsConfigMap(args.Policy)
		if !ok || len(rawPolicyPatch) == 0 {
			return jf.ErrResult("policy must be a non-empty JSON object of PascalCase UserPolicy fields; nothing changed."), nil, nil
		}
	}
	if args.EnableAllFolders != nil && *args.EnableAllFolders && len(args.EnabledFolderIDs) > 0 {
		return jf.ErrResult("enable_all_folders=true cannot be combined with enabled_folder_ids; omit enable_all_folders or set it to false to restrict library access. Nothing changed."), nil, nil
	}
	if res := jf.DestructiveDisabledError(ctx); res != nil {
		return res, nil, nil
	}

	jf.ReportProgress(ctx, req, 0, 2, "Fetching current policy...")

	uid, name, user, err := jf.ResolveUser(ctx, client, args.UserID)
	if err != nil {
		return jf.ResolveErrResult(err), nil, nil
	}
	if name == "" {
		name = uid
	}
	rawPolicyVal, hasPolicy := user["Policy"]
	if !hasPolicy || rawPolicyVal == nil {
		return jf.ErrResult("Could not read current Policy for user '%s'; refusing to overwrite permissions with defaults. Nothing changed.", name), nil, nil
	}
	currentPolicy := jf.ToMap(rawPolicyVal)

	var validatedPolicy map[string]any
	if len(rawPolicyPatch) > 0 {
		validatedPolicy, err = jf.ValidateUserPolicyPatch(currentPolicy, rawPolicyPatch)
		if err != nil {
			return jf.ErrResult("%s", err), nil, nil
		}
		if rawFolders, hasPF := validatedPolicy["EnabledFolders"]; hasPF {
			pfList := jf.SplitIDs(jf.ToStringSlice(rawFolders))
			if rawAll, hasPA := validatedPolicy["EnableAllFolders"]; hasPA && jf.GetBool(map[string]any{"v": rawAll}, "v") && len(pfList) > 0 {
				return jf.ErrResult("EnableAllFolders=true cannot be combined with EnabledFolders; omit EnableAllFolders or set it to false to restrict library access. Nothing changed."), nil, nil
			}
			if len(args.EnabledFolderIDs) == 0 && len(pfList) > 0 {
				args.EnabledFolderIDs = pfList
			}
			delete(validatedPolicy, "EnabledFolders")
		}
		if rawAll, hasPA := validatedPolicy["EnableAllFolders"]; hasPA && args.EnableAllFolders == nil {
			if b, isB := rawAll.(bool); isB {
				args.EnableAllFolders = &b
				delete(validatedPolicy, "EnableAllFolders")
			}
		}
		if args.EnableAllFolders != nil && *args.EnableAllFolders && len(args.EnabledFolderIDs) > 0 {
			return jf.ErrResult("enable_all_folders=true cannot be combined with enabled_folder_ids; omit enable_all_folders or set it to false to restrict library access. Nothing changed."), nil, nil
		}
		if rawAdmin, hasAdmin := validatedPolicy["IsAdministrator"]; hasAdmin && args.IsAdmin == nil {
			if b, isB := rawAdmin.(bool); isB {
				args.IsAdmin = &b
				delete(validatedPolicy, "IsAdministrator")
			}
		}
		if rawDis, hasDis := validatedPolicy["IsDisabled"]; hasDis && args.IsDisabled == nil {
			if b, isB := rawDis.(bool); isB {
				args.IsDisabled = &b
				delete(validatedPolicy, "IsDisabled")
			}
		}
	}

	var folderNames map[string]string
	var allLibIDs []string
	if len(args.EnabledFolderIDs) > 0 {
		resolvedFolders, fNames, serverLibIDs, err := jf.ResolveStrictLibraryIDs(ctx, client, args.EnabledFolderIDs)
		if err != nil {
			return jf.ResolveErrResult(err), nil, nil
		}
		args.EnabledFolderIDs = resolvedFolders
		folderNames = fNames
		allLibIDs = serverLibIDs
	} else if args.EnableAllFolders != nil {
		var libs []map[string]any
		if err := client.Get(ctx, "/Library/VirtualFolders", nil, &libs); err == nil && len(libs) > 0 {
			folderNames = make(map[string]string, len(libs)*2)
			for _, lib := range libs {
				id := jf.GetString(lib, "ItemId")
				n := jf.GetString(lib, "Name")
				if id != "" {
					allLibIDs = append(allLibIDs, id)
				}
				if id != "" && n != "" {
					folderNames[id] = n
					folderNames[jf.NormalizeID(id)] = n
				}
			}
		}
	}

	changeDesc, topChanged := describePolicyChanges(args, currentPolicy, folderNames, allLibIDs)
	policyAfterPatch := jf.MergeConfig(currentPolicy, validatedPolicy)
	extraChanges := jf.DiffConfig(currentPolicy, policyAfterPatch)
	if !topChanged && len(extraChanges) == 0 {
		return jf.TextResult(fmt.Sprintf("User '%s' already has those permissions; nothing changed.", name)), nil, nil
	}
	var summaryParts []string
	if topChanged {
		summaryParts = append(summaryParts, changeDesc)
	}
	if len(extraChanges) > 0 {
		summaryParts = append(summaryParts, jf.FormatConfigChanges(extraChanges))
	}
	fullChangeSummary := strings.Join(summaryParts, "; ")
	lockoutNote := policyLockoutWarning(ctx, client, uid, name, currentPolicy, args)
	if result := jf.DestructiveGate(ctx, req, args.Confirm, fmt.Sprintf("Update permissions for user '%s'? Changes: %s.%s", name, fullChangeSummary, lockoutNote)); result != nil {
		return result, nil, nil
	}

	mergedPolicy := jf.MergeConfig(currentPolicy, validatedPolicy)
	if mergedPolicy == nil {
		mergedPolicy = make(map[string]any)
	}

	jf.ReportProgress(ctx, req, 1, 2, "Applying policy changes...")

	if args.IsAdmin != nil {
		mergedPolicy["IsAdministrator"] = *args.IsAdmin
	}
	if args.IsDisabled != nil {
		mergedPolicy["IsDisabled"] = *args.IsDisabled
	}
	if len(args.EnabledFolderIDs) > 0 {
		mergedPolicy["EnableAllFolders"] = false
		mergedPolicy["EnabledFolders"] = args.EnabledFolderIDs
	} else if args.EnableAllFolders != nil {
		mergedPolicy["EnableAllFolders"] = *args.EnableAllFolders
	}
	policyEndpoint := fmt.Sprintf("/Users/%s/Policy", jf.SanitizeID(uid))
	if err := client.PostNoContent(ctx, policyEndpoint, nil, mergedPolicy); err != nil {
		return jf.WriteErrResult("Failed to update policy", err, "Check 'get' to see the user's current permissions before retrying."), nil, nil
	}
	return jf.TextResult(fmt.Sprintf("User policy updated for '%s' (%s).", name, fullChangeSummary)), nil, nil
}

func handleUsersUpdatePassword(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.UsersInput) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(args.UserID) == "" {
		return missingUserIDErr(ctx, client, args.Username, "user_id is required for update_password: pass a username or user ID"), nil, nil
	}
	if res := checkUsersStrayParams(args); res != nil {
		return res, nil, nil
	}
	clearing := args.ResetPassword != nil && *args.ResetPassword
	if clearing && (args.Password != "" || args.CurrentPassword != "") {
		return jf.ErrResult("reset_password=true clears the password and cannot be combined with password or current_password; nothing changed."), nil, nil
	}
	if !clearing && args.Password == "" {
		return jf.ErrResult("Provide password to set a new password, or set reset_password=true to clear the user's password; nothing changed."), nil, nil
	}
	if res := jf.DestructiveDisabledError(ctx); res != nil {
		return res, nil, nil
	}
	uid, name, _, err := jf.ResolveUser(ctx, client, args.UserID)
	if err != nil {
		return jf.ResolveErrResult(err), nil, nil
	}
	if name == "" {
		name = uid
	}
	params := url.Values{"userId": {uid}}
	if clearing {
		return handleUsersResetPassword(ctx, req, client, args, name, params)
	}
	return handleUsersSetPassword(ctx, req, client, args, name, params)
}

func handleUsersResetPassword(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.UsersInput, name string, params url.Values) (*mcp.CallToolResult, any, error) {
	if result := jf.DestructiveGate(ctx, req, args.Confirm, fmt.Sprintf("Clear the password for user '%s'? The account will have no password, so anyone who can reach the server can sign in as '%s'.", name, name)); result != nil {
		return result, nil, nil
	}
	if err := client.PostNoContent(ctx, "/Users/Password", params, map[string]any{"ResetPassword": true}); err != nil {
		return jf.WriteErrResult("Failed to clear password", err, "Check whether the account signs in without a password before retrying."), nil, nil
	}
	return jf.TextResult(fmt.Sprintf("Password cleared for '%s'; the account now has no password, so anyone who can reach the server can sign in as '%s'.", name, name)), nil, nil
}

func handleUsersSetPassword(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.UsersInput, name string, params url.Values) (*mcp.CallToolResult, any, error) {
	if result := jf.DestructiveGate(ctx, req, args.Confirm, fmt.Sprintf("Change the password for user '%s'? Their old password stops working immediately, and their signed-in devices must sign in again.", name)); result != nil {
		return result, nil, nil
	}
	body := map[string]any{
		"NewPw": args.Password,
	}
	if args.CurrentPassword != "" {
		body["CurrentPw"] = args.CurrentPassword
	}
	if err := client.PostNoContent(ctx, "/Users/Password", params, body); err != nil {
		return jf.WriteErrResult("Failed to update password", err, "Check whether the new password signs in before retrying."), nil, nil
	}
	return jf.TextResult(fmt.Sprintf("Password updated for '%s'; their other signed-in devices must sign in again.", name)), nil, nil
}

func handleUsersUpdateConfig(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.UsersInput) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(args.UserID) == "" {
		return missingUserIDErr(ctx, client, args.Username, "user_id is required: pass a username or user ID"), nil, nil
	}
	if args.Policy != nil || args.IsAdmin != nil || args.IsDisabled != nil || args.EnableAllFolders != nil || len(args.EnabledFolderIDs) > 0 {
		return jf.ErrResult("Permission parameters (policy, is_admin, is_disabled, enable_all_folders, enabled_folder_ids) belong on action='update_policy', not 'update_config'; nothing changed."), nil, nil
	}
	if res := checkUsersStrayParams(args); res != nil {
		return res, nil, nil
	}
	hasParam := strings.TrimSpace(args.SubtitleLanguage) != "" || strings.TrimSpace(args.AudioLanguage) != "" || args.PlayDefaultAudio != nil
	if !hasParam && args.Config == nil {
		return jf.ErrResult("Provide subtitle_language, audio_language, or play_default_audio to update preferences, or config to merge PascalCase UserConfiguration fields (there is no reset-all-preferences option); nothing changed."), nil, nil
	}
	if res := jf.DestructiveDisabledError(ctx); res != nil {
		return res, nil, nil
	}
	subLang, err := jf.ResolveCultureISO6392(ctx, client, args.SubtitleLanguage, "subtitle_language")
	if err != nil {
		return jf.ErrResult("%s", err), nil, nil
	}
	audioLang, err := jf.ResolveCultureISO6392(ctx, client, args.AudioLanguage, "audio_language")
	if err != nil {
		return jf.ErrResult("%s", err), nil, nil
	}
	var rawPatch map[string]any
	if args.Config != nil {
		var ok bool
		rawPatch, ok = jf.AsConfigMap(args.Config)
		if !ok || len(rawPatch) == 0 {
			return jf.ErrResult("config must be a non-empty JSON object of PascalCase UserConfiguration fields; nothing changed."), nil, nil
		}
	}
	uid, name, user, err := jf.ResolveUser(ctx, client, args.UserID)
	if err != nil {
		return jf.ResolveErrResult(err), nil, nil
	}
	if name == "" {
		name = uid
	}
	rawCfgVal, hasCfg := user["Configuration"]
	if !hasCfg || rawCfgVal == nil {
		return jf.ErrResult("Could not read current Configuration for user '%s'; refusing to overwrite preferences with defaults. Nothing changed.", name), nil, nil
	}
	params := url.Values{"userId": {uid}}
	current, _ := jf.AsConfigMap(rawCfgVal)

	if args.Config != nil {
		validatedRaw, err := jf.ValidateUserConfigPatch(current, rawPatch)
		if err != nil {
			return jf.ErrResult("%s", err), nil, nil
		}
		if err := normalizeConfigPatchLanguages(ctx, client, validatedRaw); err != nil {
			return jf.ErrResult("%s", err), nil, nil
		}
		patch := jf.MergeConfig(nil, validatedRaw)
		if subLang != "" {
			patch = jf.MergeConfig(patch, map[string]any{"SubtitleLanguagePreference": subLang})
		}
		if audioLang != "" {
			patch = jf.MergeConfig(patch, map[string]any{"AudioLanguagePreference": audioLang})
		}
		if args.PlayDefaultAudio != nil {
			patch = jf.MergeConfig(patch, map[string]any{"PlayDefaultAudioTrack": *args.PlayDefaultAudio})
		}
		merged := jf.MergeConfig(current, patch)
		changes := jf.DiffConfig(current, merged)
		if len(current) > 0 && len(changes) == 0 {
			return jf.TextResult(fmt.Sprintf("User '%s' already has that configuration; nothing changed.", name)), nil, nil
		}
		var warning string
		if len(current) > 0 {
			warning = fmt.Sprintf("Update configuration for user '%s'? Changes: %s. Other user preferences stay unchanged.", name, jf.FormatConfigChanges(changes))
		} else {
			warning = fmt.Sprintf("Update configuration for user '%s'? Settings: %s.", name, jf.FormatConfigChanges(changes))
		}
		if result := jf.DestructiveGate(ctx, req, args.Confirm, warning); result != nil {
			return result, nil, nil
		}
		if err := client.PostNoContent(ctx, "/Users/Configuration", params, merged); err != nil {
			return jf.WriteErrResult("Failed to update user config", err, "Check 'get' to see the user's current configuration before retrying."), nil, nil
		}
		return jf.TextResult(fmt.Sprintf("User configuration updated for '%s' (%s).", name, jf.FormatConfigChanges(changes))), nil, nil
	}

	// Typed preference fields (ungated when --disable-destructive is off, with diff and readback echo)
	patch := make(map[string]any)
	if subLang != "" {
		patch["SubtitleLanguagePreference"] = subLang
	}
	if audioLang != "" {
		patch["AudioLanguagePreference"] = audioLang
	}
	if args.PlayDefaultAudio != nil {
		patch["PlayDefaultAudioTrack"] = *args.PlayDefaultAudio
	}
	merged := jf.MergeConfig(current, patch)
	changes := jf.DiffConfig(current, merged)
	if len(current) > 0 && len(changes) == 0 {
		return jf.TextResult(fmt.Sprintf("User '%s' already has that configuration; nothing changed.", name)), nil, nil
	}
	if err := client.PostNoContent(ctx, "/Users/Configuration", params, merged); err != nil {
		return jf.WriteErrResult("Failed to update user config", err, "Check 'get' to see the user's current configuration before retrying."), nil, nil
	}
	return jf.TextResult(fmt.Sprintf("User configuration updated for '%s' (%s).", name, jf.FormatConfigChanges(changes))), nil, nil
}

func handleUsersQuickConnectStatus(ctx context.Context, client jf.Client, args jf.UsersInput) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(args.UserID) != "" {
		return jf.ErrResult("user_id is not supported for qc_status."), nil, nil
	}
	if res := checkUsersStrayParams(args); res != nil {
		return res, nil, nil
	}
	var enabled bool
	if err := client.Get(ctx, "/QuickConnect/Enabled", nil, &enabled); err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	if enabled {
		return jf.TextResult("Quick Connect is active (controlled by QuickConnectAvailable in jellyfin_server update_config_section key='root'; use qc_authorize with a device's 6-digit code to sign it in)."), nil, nil
	}
	return jf.TextResult("Quick Connect is turned off (turn it on with jellyfin_server action=update_config_section key='root' config={'QuickConnectAvailable': true}, or in Jellyfin Dashboard -> General -> Quick Connect)."), nil, nil
}

func handleUsersQuickConnectInitiate(ctx context.Context, client jf.Client, args jf.UsersInput) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(args.UserID) != "" {
		return jf.ErrResult("user_id is not supported for qc_initiate; nothing changed."), nil, nil
	}
	if res := checkUsersStrayParams(args); res != nil {
		return res, nil, nil
	}
	var result map[string]any
	if err := client.Post(ctx, "/QuickConnect/Initiate", nil, nil, &result); err != nil {
		if qcRes := quickConnectDisabledErr(ctx, client, err); qcRes != nil {
			return qcRes, nil, nil
		}
		return jf.WriteErrResult("Failed to initiate Quick Connect", err, "Check the Quick Connect client before starting another code."), nil, nil
	}
	safe := map[string]any{
		"code":          jf.GetString(result, "Code"),
		"authenticated": jf.GetBool(result, "Authenticated"),
	}
	if da := jf.GetString(result, "DateAdded"); da != "" {
		safe["date_added"] = jf.LocalDateTime(da)
	}
	return jf.TextResult(fmt.Sprintf("Quick Connect request started for this MCP client connection (Secret withheld; an administrator must authorize this code, and to sign in a TV or other device showing a code use qc_authorize):\n\n%s", jf.FormatJSON(safe))), nil, nil
}

func handleUsersQuickConnectAuthorize(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.UsersInput) (*mcp.CallToolResult, any, error) {
	code := strings.TrimSpace(args.Code)
	if code == "" {
		return jf.ErrResult("code is required for qc_authorize. Ask the user for the Quick Connect code displayed on the device they want to sign in."), nil, nil
	}
	if res := checkUsersStrayParams(args); res != nil {
		return res, nil, nil
	}
	if res := jf.DestructiveDisabledError(ctx); res != nil {
		return res, nil, nil
	}
	if !isSixDigitCode(code) {
		return jf.ErrResult("code %q is not a 6-digit Quick Connect code (such as '482913'). Ask for the 6-digit code currently shown on the device screen.", args.Code), nil, nil
	}
	var targetUserID, name string
	defaultedAdmin := false
	if strings.TrimSpace(args.UserID) != "" {
		uid, resolvedName, _, err := jf.ResolveUser(ctx, client, args.UserID)
		if err != nil {
			return jf.ResolveErrResult(err), nil, nil
		}
		targetUserID = uid
		name = resolvedName
		if name == "" {
			name = uid
		}
	} else {
		uid, err := client.GetUserID(ctx)
		if err != nil {
			return apiErr("resolve connected user", err), nil, nil
		}
		targetUserID = uid
		var u map[string]any
		if err := client.Get(ctx, "/Users/"+jf.SanitizeID(targetUserID), nil, &u); err == nil {
			name = jf.GetString(u, "Name")
			defaultedAdmin = jf.GetBool(jf.ToMap(u["Policy"]), "IsAdministrator")
		}
		if name == "" {
			name = targetUserID
		}
	}
	userLabel := fmt.Sprintf("'%s'", name)
	if defaultedAdmin {
		userLabel = fmt.Sprintf("'%s' (administrator; pass user_id to sign in as another account)", name)
	}
	if result := jf.DestructiveGate(ctx, req, args.Confirm, fmt.Sprintf("Authorize Quick Connect code '%s' for user %s? The device showing this code signs in to their account.", code, userLabel)); result != nil {
		return result, nil, nil
	}
	params := url.Values{"code": {code}}
	if targetUserID != "" {
		params.Set("userId", targetUserID)
	}
	if err := client.PostNoContent(ctx, "/QuickConnect/Authorize", params, nil); err != nil {
		if qcRes := quickConnectDisabledErr(ctx, client, err); qcRes != nil {
			return qcRes, nil, nil
		}
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
			return jf.ErrResult("Quick Connect code '%s' was not found or has expired; ask the user for the fresh 6-digit code shown on the device screen.", code), nil, nil
		}
		return jf.WriteErrResult("Failed to authorize Quick Connect", err, "Check whether the device signed in before retrying."), nil, nil
	}
	return jf.TextResult(fmt.Sprintf("Quick Connect code authorized for user '%s'.", name)), nil, nil
}

func normalizeConfigPatchLanguages(ctx context.Context, client jf.Client, patch map[string]any) error {
	for _, key := range []string{"SubtitleLanguagePreference", "AudioLanguagePreference"} {
		raw, ok := patch[key].(string)
		if !ok || strings.TrimSpace(raw) == "" {
			continue
		}
		code, err := jf.ResolveCultureISO6392(ctx, client, raw, key)
		if err != nil {
			return err
		}
		patch[key] = code
	}
	return nil
}

func isSixDigitCode(s string) bool {
	if len(s) != 6 {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func quickConnectDisabledErr(ctx context.Context, client jf.Client, err error) *mcp.CallToolResult {
	var apiErr *jf.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnauthorized {
		return nil
	}
	var enabled bool
	if statusErr := client.Get(ctx, "/QuickConnect/Enabled", nil, &enabled); statusErr == nil && !enabled {
		return jf.ErrResult("Quick Connect is disabled on this Jellyfin server (turn it on with jellyfin_server action=update_config_section key='root' config={'QuickConnectAvailable': true}).")
	}
	return nil
}

func fullLibraryList(ids []string, names map[string]string) string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if n := names[id]; n != "" {
			out = append(out, fmt.Sprintf("'%s'", n))
		} else if n := names[jf.NormalizeID(id)]; n != "" {
			out = append(out, fmt.Sprintf("'%s'", n))
		} else {
			out = append(out, id)
		}
	}
	return strings.Join(out, ", ")
}

func describePolicyChanges(args jf.UsersInput, current map[string]any, folderNames map[string]string, allLibIDs []string) (string, bool) {
	var parts []string
	if args.IsAdmin != nil {
		_, hasKey := current["IsAdministrator"]
		if !hasKey || jf.GetBool(current, "IsAdministrator") != *args.IsAdmin {
			if *args.IsAdmin {
				parts = append(parts, "grant administrator access")
			} else {
				parts = append(parts, "remove administrator access")
			}
		}
	}
	if args.IsDisabled != nil {
		_, hasKey := current["IsDisabled"]
		if !hasKey || jf.GetBool(current, "IsDisabled") != *args.IsDisabled {
			if *args.IsDisabled {
				parts = append(parts, "disable account (signed-in devices are signed out)")
			} else {
				parts = append(parts, "re-enable account")
			}
		}
	}
	if len(args.EnabledFolderIDs) > 0 {
		if !sameFolderAccess(current, false, args.EnabledFolderIDs) {
			msg := fmt.Sprintf("restrict library access to %s", fullLibraryList(args.EnabledFolderIDs, folderNames))
			lost := lostLibraryIDs(current, args.EnabledFolderIDs, allLibIDs)
			if len(lost) > 0 {
				msg += fmt.Sprintf(" (loses access to %s)", fullLibraryList(lost, folderNames))
			}
			parts = append(parts, msg)
		}
	} else if args.EnableAllFolders != nil {
		_, hasKey := current["EnableAllFolders"]
		if *args.EnableAllFolders {
			if !hasKey || !jf.GetBool(current, "EnableAllFolders") {
				parts = append(parts, "grant access to all libraries")
			}
		} else {
			if !hasKey || jf.GetBool(current, "EnableAllFolders") {
				existing := jf.ToStringSlice(current["EnabledFolders"])
				if len(existing) == 0 {
					parts = append(parts, "remove access to all libraries (no libraries enabled)")
				} else {
					msg := fmt.Sprintf("turn off access to all libraries and restrict to %s", fullLibraryList(existing, folderNames))
					lost := lostLibraryIDs(current, existing, allLibIDs)
					if len(lost) > 0 {
						msg += fmt.Sprintf(" (loses access to %s)", fullLibraryList(lost, folderNames))
					}
					parts = append(parts, msg)
				}
			}
		}
	}
	return strings.Join(parts, ", "), len(parts) > 0
}

func sameFolderAccess(current map[string]any, wantAll bool, wantIDs []string) bool {
	if current == nil {
		return false
	}
	_, hasAll := current["EnableAllFolders"]
	if !hasAll {
		return false
	}
	curAll := jf.GetBool(current, "EnableAllFolders")
	if wantAll {
		return curAll
	}
	if curAll {
		return false
	}
	curIDs := jf.ToStringSlice(current["EnabledFolders"])
	if len(curIDs) != len(wantIDs) {
		return false
	}
	curSet := make(map[string]bool, len(curIDs))
	for _, id := range curIDs {
		curSet[jf.NormalizeID(id)] = true
	}
	for _, id := range wantIDs {
		if !curSet[jf.NormalizeID(id)] {
			return false
		}
	}
	return true
}

func lostLibraryIDs(current map[string]any, nextIDs, allLibIDs []string) []string {
	keep := make(map[string]bool, len(nextIDs))
	for _, id := range nextIDs {
		keep[jf.NormalizeID(id)] = true
	}
	var prev []string
	if current != nil && jf.GetBool(current, "EnableAllFolders") {
		prev = allLibIDs
	} else if current != nil {
		prev = jf.ToStringSlice(current["EnabledFolders"])
	}
	var lost []string
	seen := make(map[string]bool)
	for _, id := range prev {
		norm := jf.NormalizeID(id)
		if norm != "" && !keep[norm] && !seen[norm] {
			seen[norm] = true
			lost = append(lost, id)
		}
	}
	return lost
}

func policyLockoutWarning(ctx context.Context, client jf.Client, targetUID, targetName string, currentPolicy map[string]any, args jf.UsersInput) string {
	removingAdmin := args.IsAdmin != nil && !*args.IsAdmin
	disabling := args.IsDisabled != nil && *args.IsDisabled
	if !removingAdmin && !disabling {
		return ""
	}
	var notes []string
	if callerID, err := client.GetUserID(ctx); err == nil && callerID != "" && jf.NormalizeID(callerID) == jf.NormalizeID(targetUID) {
		notes = append(notes, "Warning: this is the connected account, so applying this change may lock out this connection.")
	}
	if currentPolicy != nil && jf.GetBool(currentPolicy, "IsAdministrator") && !jf.GetBool(currentPolicy, "IsDisabled") {
		var users []map[string]any
		if err := client.Get(ctx, "/Users", nil, &users); err == nil && len(users) > 0 {
			activeAdmins := 0
			for _, u := range users {
				p := jf.ToMap(u["Policy"])
				if p != nil && jf.GetBool(p, "IsAdministrator") && !jf.GetBool(p, "IsDisabled") {
					activeAdmins++
				}
			}
			if activeAdmins <= 1 {
				notes = append(notes, fmt.Sprintf("Warning: '%s' is the last active administrator on the server.", targetName))
			}
		}
	}
	if len(notes) == 0 {
		return ""
	}
	return " " + strings.Join(notes, " ")
}

// userName returns the user's name for a message, or the ID when it cannot be read.
func userName(ctx context.Context, client jf.Client, userID string) string {
	var user map[string]any
	if err := client.Get(ctx, "/Users/"+jf.SanitizeID(userID), nil, &user); err == nil {
		if name := jf.GetString(user, "Name"); name != "" {
			return name
		}
	}
	return userID
}

func missingUserIDErr(ctx context.Context, client jf.Client, username, fallback string) *mcp.CallToolResult {
	if u := strings.TrimSpace(username); u != "" {
		return jf.ErrResult("username is only for action=create; pass user_id=%q instead. Nothing changed.", u)
	}
	if callerID, err := client.GetUserID(ctx); err == nil && strings.TrimSpace(callerID) != "" {
		callerName := jf.CallerUserName(client, callerID)
		if callerName == "" || callerName == callerID {
			var u map[string]any
			if getErr := client.Get(ctx, "/Users/"+jf.SanitizeID(callerID), nil, &u); getErr == nil {
				if n := strings.TrimSpace(jf.GetString(u, "Name")); n != "" {
					callerName = n
				}
			}
		}
		if callerName != "" && callerName != callerID {
			return jf.ErrResult("%s (the connected account is '%s').", fallback, callerName)
		}
		return jf.ErrResult("%s (the connected account ID is '%s').", fallback, callerID)
	}
	return jf.ErrResult("%s.", fallback)
}

func checkUsersStrayParams(args jf.UsersInput) *mcp.CallToolResult {
	allow := make(map[string]bool)
	isWrite := true
	switch args.Action {
	case "list", "qc_status":
		isWrite = false
	case "get":
		isWrite = false
		allow["user_id"] = true
	case "create":
		allow["username"] = true
		allow["password"] = true
	case "rename":
		allow["user_id"] = true
		allow["new_name"] = true
		allow["confirm"] = true
	case "delete":
		allow["user_id"] = true
		allow["confirm"] = true
	case "update_policy":
		allow["user_id"] = true
		allow["is_admin"] = true
		allow["is_disabled"] = true
		allow["enable_all_folders"] = true
		allow["enabled_folder_ids"] = true
		allow["policy"] = true
		allow["confirm"] = true
	case "update_password":
		allow["user_id"] = true
		allow["password"] = true
		allow["current_password"] = true
		allow["reset_password"] = true
		allow["confirm"] = true
	case "update_config":
		allow["user_id"] = true
		allow["config"] = true
		allow["subtitle_language"] = true
		allow["audio_language"] = true
		allow["play_default_audio"] = true
		allow["confirm"] = true
	case "qc_initiate":
	case "qc_authorize":
		allow["user_id"] = true
		allow["code"] = true
		allow["confirm"] = true
	default:
		return nil
	}

	var stray []string
	check := func(name string, set bool) {
		if set && !allow[name] {
			stray = append(stray, name)
		}
	}
	check("user_id", strings.TrimSpace(args.UserID) != "")
	check("username", strings.TrimSpace(args.Username) != "")
	check("new_name", strings.TrimSpace(args.NewName) != "")
	check("password", args.Password != "")
	check("current_password", args.CurrentPassword != "")
	check("reset_password", args.ResetPassword != nil)
	check("is_admin", args.IsAdmin != nil)
	check("is_disabled", args.IsDisabled != nil)
	check("enable_all_folders", args.EnableAllFolders != nil)
	check("enabled_folder_ids", len(args.EnabledFolderIDs) > 0)
	check("policy", args.Policy != nil)
	check("config", args.Config != nil)
	check("code", strings.TrimSpace(args.Code) != "")
	check("subtitle_language", strings.TrimSpace(args.SubtitleLanguage) != "")
	check("audio_language", strings.TrimSpace(args.AudioLanguage) != "")
	check("play_default_audio", args.PlayDefaultAudio != nil)
	check("confirm", args.Confirm != nil)

	if len(stray) == 0 {
		return nil
	}
	suffix := ""
	if isWrite {
		suffix = "; nothing changed"
	}
	if len(stray) == 1 {
		return jf.ErrResult("Parameter '%s' is not supported for action '%s'%s.", stray[0], args.Action, suffix)
	}
	return jf.ErrResult("Parameters %s are not supported for action '%s'%s.", strings.Join(stray, ", "), args.Action, suffix)
}
