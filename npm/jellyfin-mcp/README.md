# @jaredtrent/jellyfin-mcp

jellyfin-mcp connects an MCP client to your [Jellyfin](https://jellyfin.org) server, so you can ask about your library and manage Jellyfin in plain language. Answers come from what you actually own, whether you're deciding what to watch, keeping your library in order, or looking after the setup itself.

Ask for anything you'd otherwise click through Jellyfin to find or do: pick a film you haven't seen for tonight, put the next episode on the living room TV, replace a mismatched poster, grab subtitles for a new download, or check why a stream keeps buffering. High-impact changes, such as deleting media or restarting Jellyfin, wait for your confirmation.

It works with Claude Desktop, Claude Code, VS Code, Cursor, Open WebUI, and other MCP clients, through 25 tools, 13 live resources, 11 reference guides, and 19 prompts. Requires Jellyfin 10.11 or 12.x.

This package installs a compiled Go binary for your platform (macOS, Linux, or Windows on x64 and ARM64) and runs it directly. For standalone binary downloads, Docker images, and troubleshooting, see the [GitHub repository](https://github.com/jaredtrent/jellyfin-mcp).

jellyfin-mcp is a fan project. It isn't associated with the Jellyfin project or its team.

## Quick Start

Add `jellyfin-mcp` to your MCP client configuration, replacing `http://YOUR_SERVER:8096` (use `https://YOUR_SERVER:8920` only if HTTPS is enabled in Jellyfin) and `your_api_key` (created in Jellyfin under Dashboard > Advanced > API Keys):

```json
{
  "mcpServers": {
    "jellyfin-mcp": {
      "command": "npx",
      "args": ["-y", "@jaredtrent/jellyfin-mcp"],
      "env": {
        "JELLYFIN_URL": "http://YOUR_SERVER:8096",
        "JELLYFIN_API_KEY": "your_api_key"
      }
    }
  }
}
```

Pick your client below for client-specific setup:

<details>
<summary><b>Claude Code</b></summary>

Register jellyfin-mcp from your terminal (`-s user` makes it available across all projects):

```sh
claude mcp add -s user jellyfin-mcp \
  -e JELLYFIN_URL=http://YOUR_SERVER:8096 \
  -e JELLYFIN_API_KEY=your_api_key \
  -- npx -y @jaredtrent/jellyfin-mcp
```

</details>

<details>
<summary><b>VS Code and GitHub Copilot</b></summary>

Install from the [GitHub MCP Registry](https://github.com/mcp/jaredtrent/jellyfin-mcp) or search `@mcp jellyfin-mcp` in the Extensions view. To edit `.vscode/mcp.json` by hand, use `inputs` so your API key stays out of git:

```json
{
  "inputs": [
    {
      "type": "promptString",
      "id": "jellyfin_url",
      "description": "Jellyfin server URL (such as http://YOUR_SERVER:8096)"
    },
    {
      "type": "promptString",
      "id": "jellyfin_api_key",
      "description": "Jellyfin API key",
      "password": true
    }
  ],
  "servers": {
    "jellyfin-mcp": {
      "type": "stdio",
      "command": "npx",
      "args": ["-y", "@jaredtrent/jellyfin-mcp"],
      "env": {
        "JELLYFIN_URL": "${input:jellyfin_url}",
        "JELLYFIN_API_KEY": "${input:jellyfin_api_key}"
      }
    }
  }
}
```

</details>

<details>
<summary><b>Cursor, Windsurf, and Claude Desktop</b></summary>

Add the `mcpServers` JSON block above to `~/.cursor/mcp.json` for Cursor, `~/.codeium/windsurf/mcp_config.json` for Windsurf, or Claude Desktop's Developer config (if Claude Desktop cannot find `npx` on its GUI PATH, install the [standalone binary](https://github.com/jaredtrent/jellyfin-mcp#2-install-jellyfin-mcp) instead).

</details>

<details>
<summary><b>Codex, Gemini CLI, and OpenCode</b></summary>

For OpenAI Codex, add `[mcp_servers.jellyfin-mcp]` with `command = "npx"` and `args = ["-y", "@jaredtrent/jellyfin-mcp"]` in `~/.codex/config.toml`. For Gemini CLI, add the `mcpServers` JSON block above to `~/.gemini/settings.json`. For OpenCode, set `"type": "local"` and `"command": ["npx", "-y", "@jaredtrent/jellyfin-mcp"]` in `~/.config/opencode/opencode.json`.

</details>

<details>
<summary><b>MetaMCP and Open WebUI</b></summary>

MetaMCP includes `npx` in its container and accepts the `mcpServers` JSON block above over stdio. Open WebUI 0.6.31+ connects over Streamable HTTP (`--http`) at `http://YOUR_HOST:8080/mcp`; see the [GitHub README](https://github.com/jaredtrent/jellyfin-mcp#3-connect-your-mcp-client) for HTTP and token-budget details.

</details>

## Environment Variables

MCP clients rarely forward your shell environment to stdio servers, so set these in the client's `env` block:

| Variable | Required | Default | Description |
|----------|----------|---------|-------------|
| `JELLYFIN_API_KEY` | Yes | none | API key from the Jellyfin dashboard |
| `JELLYFIN_URL` | No | placeholder URL | Jellyfin URL, such as `http://YOUR_SERVER:8096` (or `https://YOUR_SERVER:8920` with HTTPS). Always set this, because the default is a placeholder. |
| `HTTP_TOKEN` | No | none | Bearer token for `--http`, used in place of `--http-token` to keep the secret out of the process list |
| `JELLYFIN_USER_ID` | No | first administrator | User ID or username for user-scoped calls. Defaults to a user token's own user, or the first admin for an API key. |
| `TZ` | No | system time zone | IANA time zone (such as `America/New_York`) for today's date, date inputs, and result timestamps. Docker defaults to UTC, unknown zones fall back to UTC with a warning, and Windows uses the system zone. |

## Flags

Append flags after `"@jaredtrent/jellyfin-mcp"` in your client's `"args"` array:

```json
"args": ["-y", "@jaredtrent/jellyfin-mcp", "--toolsets", "find-media,monitor-media"]
```

| Flag | Description | Default |
|------|-------------|---------|
| `--toolsets` | Register only the named comma-separated toolset groups (`find-media`, `monitor-media`, `monitor-server`, `my-media`, `control-playback`, `manage-media`, `admin-server`, `live-tv`; older group names are still accepted). Over `--http`, `/mcp?toolsets=...&read_only=true` narrows startup flags on each connection. | all |
| `--read-only` | Register only read-only tools and read actions of mixed tools, overriding `--toolsets` | off |
| `--disable-destructive` | Refuse destructive writes and admin changes while allowing other writes | off |
| `--http` | Serve Streamable HTTP at `/mcp` and `/health` instead of stdio | off |
| `--addr` | Set the HTTP listen address (with `--http`) | `127.0.0.1:8080` |
| `--http-token` | Set the HTTP bearer token, required beyond localhost (prefer `HTTP_TOKEN` to keep it out of the process list) | none |

<details>
<summary><b>Operations blocked by <code>--disable-destructive</code></b></summary>

Non-destructive writes (playlists, favorites, played state, library scans, and non-overwriting additions) keep working, while jellyfin-mcp refuses:

- **Media and metadata**: Item deletions, collection or item removals, metadata or image replacements, and video version merges or splits
- **Users and access**: Password or policy changes, user deletions, Quick Connect authorizations, device sign-outs, and API key creation or revocation
- **Plugins and Jellyfin state**: Plugin disables or uninstalls, backup restores, task trigger edits, task or recording cancellations, configuration updates, and restarts or shutdowns

</details>

## Tools (25)

The 25 tools form eight `<verb>-<noun>` groups (~8,450 context tokens total, including ~650 tokens of server instructions). `find-*` and `monitor-*` groups are strictly read-only:

<details>
<summary><strong>find-media</strong> (read-only, ~3,000 tokens): search, library browsing, recommendations, catalog reports</summary>

Shared tools register only their read-only actions in this group:

| Tool | Description |
|------|-------------|
| `jellyfin_libraries` | List media libraries and their IDs |
| `jellyfin_search` | Search media by title, or search people, studios, artists, and genres |
| `jellyfin_browse` | Filter items by library, genre, year, cast, rating, language, resolution (`sd` through `8k` or pixel bounds), series grouping, or watch state |
| `jellyfin_get_item` | Get full item metadata, cast, codecs, ratings, provider IDs, chapters, and collections |
| `jellyfin_recommendations` | Get user suggestions, next-up and upcoming episodes, latest additions, and similar items |
| `jellyfin_item_extras` | Inspect playback diagnostics, special features, trailers, theme media, markers, and download links |
| `jellyfin_tv_shows` | Browse series, seasons, episodes, and next-up progress |
| `jellyfin_music` | Browse artists, album artists, and genres, and generate instant mixes |
| `jellyfin_analytics` | Report library counts, sizes, codecs, resolutions, duplicates, recent additions, and unplayed titles |
| `jellyfin_user_data`, `jellyfin_playlists`, `jellyfin_metadata`, `jellyfin_subtitles_lyrics`, `jellyfin_images` | Read favorites, playlists, provider metadata, subtitles, lyrics, and artwork (read-only actions) |

</details>

<details>
<summary><strong>monitor-media</strong> (read-only, ~550 tokens): watch history, household stats, sessions</summary>

Read-only tools for playback activity across your household:

| Tool | Description |
|------|-------------|
| `jellyfin_playback_stats` | Query verified watch history, played state by user, household top plays, and items unwatched by all users |
| `jellyfin_sessions` | List active playback sessions (with transcode details and remote IP) and resumable items |

</details>

<details>
<summary><strong>monitor-server</strong> (read-only, ~1,400 tokens): Jellyfin health, logs, activity, read-only admin views</summary>

Read-only tools and admin views for monitoring Jellyfin:

| Tool | Description |
|------|-------------|
| `jellyfin_system_info` | Inspect Jellyfin version, health, storage, activity log, and server log files |
| `jellyfin_sessions` | List active playback sessions and resumable items |
| `jellyfin_server`, `jellyfin_users`, `jellyfin_devices`, `jellyfin_plugins`, `jellyfin_library_manage` | Inspect settings, backups, tasks, users, devices, API keys, plugins, and folders (read-only actions) |

</details>

<details>
<summary><strong>my-media</strong> (~650 tokens): favorites, play state, playlists</summary>

Personal library state and playlist tools:

| Tool | Description |
|------|-------------|
| `jellyfin_user_data` | Read and update favorites, ratings, and played state |
| `jellyfin_playlists` | Create, inspect, rename, share, reorder, deduplicate, and delete playlists |

</details>

<details>
<summary><strong>control-playback</strong> (~520 tokens): sessions, playback startup, remote transport control</summary>

Session lookup and remote player control tools:

| Tool | Description |
|------|-------------|
| `jellyfin_sessions` | List active playback sessions and resumable items |
| `jellyfin_playback` | Start playback (`PlayNow`, `PlayNext`, `PlayLast`) and control transport, seek, volume, tracks, UI navigation, and player messages |

</details>

<details>
<summary><strong>manage-media</strong> (~1,800 tokens): collections, metadata, versions, subtitles, artwork, scans</summary>

Library curation tools without user or server administration:

| Tool | Description |
|------|-------------|
| `jellyfin_collections` | Create and delete BoxSet collections, edit members, and list collections containing an item |
| `jellyfin_metadata` | Search online providers, edit single or batch metadata, and merge or split video versions |
| `jellyfin_subtitles_lyrics` | Read, search, preview, download, upload, and delete subtitles and lyrics, and list fallback fonts |
| `jellyfin_images` | List, fetch URLs for, download from providers, and upload item artwork |
| `jellyfin_library_manage` | List library folders, scan libraries or paths, and refresh item metadata (`list_folders`, `scan`, `refresh_item`) |

</details>

<details>
<summary><strong>admin-server</strong> (~2,250 tokens): system, users, library folders, plugins, devices, settings</summary>

Full Jellyfin administration tools:

| Tool | Description |
|------|-------------|
| `jellyfin_system_info` | Inspect Jellyfin version, health, storage, activity log, and log files |
| `jellyfin_users` | Create, update, and delete users, and manage permissions and Quick Connect |
| `jellyfin_library_manage` | Run scans, refresh metadata, delete items, manage library folders, and browse the host filesystem |
| `jellyfin_plugins` | Install, configure, enable, disable, and uninstall plugins and repositories |
| `jellyfin_devices` | List, rename, and sign out playback devices, and create or revoke API keys |
| `jellyfin_server` | Read and update settings, create and restore backups, manage tasks and triggers, and restart or shut down Jellyfin |

</details>

<details>
<summary><strong>live-tv</strong> (~300 tokens): guide, channels, DVR</summary>

Live television and DVR management:

| Tool | Description |
|------|-------------|
| `jellyfin_live_tv` | Browse channels and the guide, inspect tuners, and manage DVR recordings, timers, and series rules |

</details>

## Resources and Prompts

Beyond tools, jellyfin-mcp exposes 13 live `jellyfin://` resources (with optional change subscriptions), 11 built-in Jellyfin reference guides (`jellyfin://guides/*`), and 19 multi-step prompts: `find-and-play`, `resume-watching`, `whats-new`, `movie-night`, `music-listen`, `binge-watch`, `fix-subtitles`, `who-is-watching`, `troubleshoot`, `bulk-metadata-fix`, `subtitle-audit`, `library-report`, `duplicate-finder`, `watch-history`, `codec-optimize`, `parental-controls`, `server-setup`, `library-health`, and `syncplay-help`.

## Safety

All toolsets are enabled by default, and you can layer restrictions as needed:

- **Write confirmation**: High-impact writes prompt for confirmation through MCP form elicitation (which `confirm=true` cannot bypass), or require you to approve a `confirm=true` retry on other clients. Unanswered forms expire after 10 minutes on clients older than MCP 2026-07-28, and server instructions tell the model to ask before any other write.
- **Access flags**: `--read-only`, `--disable-destructive`, and `--toolsets` restrict what a connection can see or change.
- **HTTP auth**: `--http` refuses to bind beyond localhost without `HTTP_TOKEN` or `--http-token`.

## License

Released under the [MIT License](https://github.com/jaredtrent/jellyfin-mcp/blob/main/LICENSE).
