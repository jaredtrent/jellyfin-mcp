# jellyfin-mcp

[![CI](https://github.com/jaredtrent/jellyfin-mcp/actions/workflows/ci.yml/badge.svg)](https://github.com/jaredtrent/jellyfin-mcp/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.26+-00ADD8.svg)](https://go.dev)
[![npm](https://img.shields.io/npm/v/@jaredtrent/jellyfin-mcp)](https://www.npmjs.com/package/@jaredtrent/jellyfin-mcp)

**jellyfin-mcp** is an MCP server for [Jellyfin](https://jellyfin.org). It can help you use, control, manage, troubleshoot, or administer just about anything on a Jellyfin server... by using AI.

_**MCP** ([Model Context Protocol](https://modelcontextprotocol.io/docs/2026-07-28/getting-started/intro)) is an open-source standard for connecting AI applications to external systems. Jellyfin is self-hosted software for media like video or music._

Ask for anything Jellyfin-related: get recommendations for what to watch, play or control content on a device, check and fix artwork, metadata, or subtitles, get info about usage, troubleshoot playback issues, or just keep an eye on your server to make sure it runs well. jellyfin-mcp puts safety and permissions front and center for every tool call, has been tested extensively, and is customizable to the level of access you want to grant.

It should work with any MCP-compliant client, such as Claude Desktop, Claude Code, ChatGPT, Google Antigravity, VS Code, Cursor, Open WebUI, and OpenCode. jellyfin-mcp complies with the letter and the spirit of the MCP specification and works great even with lower-cost, lower-tier, and self-hosted LLMs.

jellyfin-mcp is a fan project. It isn't associated with the Jellyfin project or its team.

**[What It Does](#what-it-does)** · **[Setup](#setup)** · **[Transport](#transport)** · **[Docker](#docker)** · **[Configuration](#configuration)** · **[MCP Capabilities](#mcp-capabilities)** · **[Troubleshooting](#troubleshooting)** · **[Notes](#notes)**

## What It Does

jellyfin-mcp covers playback, library upkeep, and server administration:

- **Find and play media**: Search across libraries and start playback on any active player.
- **Browse and filter**: Narrow by genre, year, actor, studio, rating, language, resolution, or watch state.
- **Get recommendations**: Pull suggestions from your own library, never from an outside site.
- **Control playback**: Play, pause, seek, stop, skip, and set the volume on any device.
- **Play music**: Browse artists, albums, and genres, and build an instant mix.
- **Manage playlists and collections**: Create, edit, reorder, and deduplicate playlists and box sets.
- **Find subtitles and lyrics**: Search, download, and audit libraries for missing subtitles or lyrics.
- **Fix metadata**: Edit titles, genres, ratings, and artwork in batches, re-identify items, and merge versions.
- **Report on the library**: Check watch history, codec and resolution breakdowns, sizes, and duplicates.
- **Troubleshoot Jellyfin**: Read logs, find failed tasks, and diagnose transcoding or buffering problems.
- **Administer Jellyfin**: Manage users, library scans, scheduled tasks, plugins, devices, and backups.
- **Manage Live TV and DVR**: Browse channels and guide data, and schedule recordings or series timers.
- **Set up SyncPlay**: Troubleshoot watch-together groups with a built-in guide and prompt.

It also bundles 11 Jellyfin setup guides and 19 multi-step prompts such as `movie-night`, `library-health`, and `codec-optimize` ([MCP Capabilities](#mcp-capabilities)).

### Safety Controls

All toolsets are enabled by default. Restrict access at startup or on each HTTP connection:

- **Read-only mode**: `--read-only` registers only read-only tools and the read actions of mixed tools ([Flags](#flags)).
- **Destructive-action lock**: `--disable-destructive` blocks deletions, replacements, restores, restarts, and admin changes while keeping other writes ([Flags](#flags)).
- **Toolset scoping**: `--toolsets` and `/mcp?toolsets=...` register only the tool groups you name ([Toolsets](#toolsets), [Access Control Examples](#access-control-examples)).
- **Write confirmation**: High-impact writes prompt for confirmation through MCP form elicitation, or require you to approve a `confirm=true` retry on other clients. Unanswered forms expire after 10 minutes on clients older than MCP 2026-07-28, and server instructions tell the model to ask before any other write.
- **HTTP authentication**: `--http` requires a bearer token whenever listening beyond localhost ([Transport](#transport)).

## Setup

You need an MCP client and Jellyfin 10.11 or 12.x ([Notes](#notes)).

### 1. Get a Jellyfin API Key

Create a dedicated key in Jellyfin so you can revoke it independently:

1. Open Dashboard > Advanced > API Keys in the Jellyfin web interface.
2. Select +, name the key (for example, `MCP`), and copy it.

### 2. Install jellyfin-mcp

With [Node.js 16+](https://nodejs.org/), skip to [3. Connect Your MCP Client](#3-connect-your-mcp-client) and use `npx -y @jaredtrent/jellyfin-mcp`, which downloads and runs the compiled Go binary for your platform (macOS, Linux, or Windows on x64 and ARM64). For containers, see [Docker](#docker).

For the standalone binary with no runtime dependencies, pick your environment:

<details>
<summary><b>macOS (standalone binary)</b></summary>

Download the build for your Mac's chip into `/usr/local/bin`:

```sh
chip=$([ "$(uname -m)" = arm64 ] && echo apple-silicon || echo intel)
sudo mkdir -p /usr/local/bin
curl -fsSL "https://github.com/jaredtrent/jellyfin-mcp/releases/latest/download/jellyfin-mcp_macOS_$chip.tar.gz" | sudo tar -xz -C /usr/local/bin jellyfin-mcp
jellyfin-mcp --help
```

Re-run to update, or run `sudo rm /usr/local/bin/jellyfin-mcp` to uninstall. If macOS blocks a browser download, clear the quarantine flag with `xattr -d com.apple.quarantine /usr/local/bin/jellyfin-mcp` ([Troubleshooting](#troubleshooting)).

</details>

<details>
<summary><b>Linux (standalone binary)</b></summary>

Download the build for your architecture into `/usr/local/bin`:

```sh
arch=$([ "$(uname -m)" = aarch64 ] && echo arm64 || echo x64)
curl -fsSL "https://github.com/jaredtrent/jellyfin-mcp/releases/latest/download/jellyfin-mcp_linux_$arch.tar.gz" | sudo tar -xz -C /usr/local/bin jellyfin-mcp
jellyfin-mcp --help
```

</details>

<details>
<summary><b>Windows (standalone binary)</b></summary>

Download `jellyfin-mcp_windows_x64.zip` (or `jellyfin-mcp_windows_arm64.zip` on ARM) from [Releases](https://github.com/jaredtrent/jellyfin-mcp/releases/latest), extract `jellyfin-mcp.exe` to a permanent folder such as `C:\Tools\jellyfin-mcp`, and note its full path.

</details>

<details>
<summary><b>Go toolchain (source build)</b></summary>

With [Go 1.26+](https://go.dev/dl/), build the latest commit on `main` into `$GOPATH/bin` (usually `~/go/bin`):

```sh
go install github.com/jaredtrent/jellyfin-mcp@latest
```

Use the full binary path in your client config. Avoid `go run github.com/jaredtrent/jellyfin-mcp@latest` for daily use: compiling at startup requires `go` on the client's PATH and can time out.

</details>

### 3. Connect Your MCP Client

Replace `http://YOUR_SERVER:8096` (use `https://YOUR_SERVER:8920` only if HTTPS is enabled in Jellyfin) and `your_api_key` below. For optional settings and flags, see [Environment Variables](#environment-variables) and [Flags](#flags).

Most MCP clients accept this `mcpServers` configuration:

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

For a standalone binary install, set `"command"` to its full path (such as `"/usr/local/bin/jellyfin-mcp"` or `"C:\\Tools\\jellyfin-mcp\\jellyfin-mcp.exe"`) and leave out `"args"`.

Pick your client for specific setup steps:

<details>
<summary><b>Claude Desktop</b></summary>

Claude Desktop doesn't load your shell PATH, so use the standalone binary's full path:

1. Choose Claude > Settings… > Developer > Edit Config.
2. Add jellyfin-mcp (double backslashes on Windows, such as `"C:\\Tools\\jellyfin-mcp\\jellyfin-mcp.exe"`):

   ```json
   {
     "mcpServers": {
       "jellyfin-mcp": {
         "command": "/usr/local/bin/jellyfin-mcp",
         "env": {
           "JELLYFIN_URL": "http://YOUR_SERVER:8096",
           "JELLYFIN_API_KEY": "your_api_key"
         }
       }
     }
   }
   ```

3. Quit Claude Desktop completely (Command-Q on macOS, or from the system tray on Windows) and reopen it. Closing the window leaves it running.
4. Click + in the message box, open Connectors, and check for jellyfin-mcp ([Troubleshooting](#troubleshooting)).

</details>

<details>
<summary><b>Claude Code</b></summary>

Register jellyfin-mcp from your terminal:

```sh
claude mcp add -s user jellyfin-mcp \
  -e JELLYFIN_URL=http://YOUR_SERVER:8096 \
  -e JELLYFIN_API_KEY=your_api_key \
  -- npx -y @jaredtrent/jellyfin-mcp
```

For a standalone binary, replace `npx -y @jaredtrent/jellyfin-mcp` with the binary name or path (such as `~/go/bin/jellyfin-mcp`). `-s user` registers across all projects. Pass one `-e` flag for each variable before `--`, then check `claude mcp list`.

</details>

<details>
<summary><b>VS Code and GitHub Copilot</b></summary>

Install from the [GitHub MCP Registry](https://github.com/mcp/jaredtrent/jellyfin-mcp) or search `@mcp jellyfin-mcp` in the Extensions view; VS Code prompts for your URL and API key on start.

To set up `.vscode/mcp.json` by hand, use `inputs` so your API key stays out of git:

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
<summary><b>Cursor and Windsurf</b></summary>

Add the standard `mcpServers` JSON block above to `~/.cursor/mcp.json` (or `.cursor/mcp.json` in a workspace) for Cursor, or to `~/.codeium/windsurf/mcp_config.json` for Windsurf.

</details>

<details>
<summary><b>Codex and Gemini CLI</b></summary>

For OpenAI Codex, add to `~/.codex/config.toml`:

```toml
[mcp_servers.jellyfin-mcp]
command = "npx"
args = ["-y", "@jaredtrent/jellyfin-mcp"]
env = { JELLYFIN_URL = "http://YOUR_SERVER:8096", JELLYFIN_API_KEY = "your_api_key" }
```

For Gemini CLI, add the standard `mcpServers` JSON block above to `~/.gemini/settings.json`.

</details>

<details>
<summary><b>OpenCode</b></summary>

Add jellyfin-mcp to `~/.config/opencode/opencode.json` or `opencode.json` in a project root:

```json
{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "jellyfin-mcp": {
      "type": "local",
      "command": ["npx", "-y", "@jaredtrent/jellyfin-mcp"],
      "enabled": true,
      "environment": {
        "JELLYFIN_URL": "http://YOUR_SERVER:8096",
        "JELLYFIN_API_KEY": "your_api_key"
      }
    }
  }
}
```

For a standalone binary, set `"command": ["jellyfin-mcp"]`.

</details>

<details>
<summary><b>Open WebUI</b></summary>

Start jellyfin-mcp in HTTP mode ([Transport](#transport) or [Docker](#docker)), then connect Open WebUI 0.6.31+:

1. Go to Admin Panel > Settings > Tools > Integrations, and select + next to External Tool Servers.
2. Set **Type** to `MCP Streamable HTTP`.
3. Set **URL** to `http://YOUR_HOST:8080/mcp` (or `?toolsets=find-media`; see [Toolsets](#toolsets)), set **Auth** to `Bearer` with your HTTP token, and save.
4. Enable jellyfin-mcp in each chat under Integrations > Tools, or attach scoped URLs to presets in Workspace > Models.

All 25 tools take ~8,450 context tokens. For smaller local models, set `num_ctx` to at least `16384` and scope URLs with `?toolsets=...` (`find-media` takes ~3,650 tokens) rather than enabling client-side Tool Search.

</details>

<details>
<summary><b>MetaMCP</b></summary>

MetaMCP's container includes `npx`, so run jellyfin-mcp over stdio with the standard `mcpServers` JSON block above (append `"--toolsets", "find-media,monitor-media"` to `"args"` to scope tools; see [Toolsets](#toolsets)).

To connect over HTTP instead ([Transport](#transport)), run `HTTP_TOKEN=your_secret_token jellyfin-mcp --http` on the host and point MetaMCP at `http://host.docker.internal:8080/mcp` (on Linux, add `--addr 0.0.0.0:8080` and use the host's LAN IP).

</details>

### 4. Try Asking

Verify the connection with a read-only question, then try a task:

- `"What libraries do I have?"`
- `"Pick a thriller or sci-fi movie I haven't seen that's under two hours."`
- `"Play the next episode of (show) on the living room TV."`
- `"Do I have any duplicate movies, or recent additions missing English subtitles?"`
- `"Why did the stream on the living room TV just buffer?"`

## Transport

jellyfin-mcp supports both standard MCP transports:

| Transport | Flag | Best fit |
|-----------|------|----------|
| stdio | none (default) | Local clients that spawn a subprocess (Claude Desktop, Claude Code, VS Code, Cursor, OpenCode) |
| Streamable HTTP | `--http` | Remote or containerized deployments and URL-based clients (Open WebUI, MetaMCP) |

Over **Streamable HTTP**, jellyfin-mcp serves `/mcp` (two-way streaming) and `/health` (`{"status":"ok"}`):

```sh
jellyfin-mcp --http                                                   # Localhost only (127.0.0.1:8080)
HTTP_TOKEN=your_secret_token jellyfin-mcp --http --addr 0.0.0.0:8080  # Non-localhost (token required)
```

Append `?toolsets=find-media,...` or `?read_only=true` to `/mcp` to narrow a client's connection without running separate processes ([Toolsets](#toolsets)). Clients on MCP 2026-07-28 or later send independent requests with no session. Older clients get a session that expires after 30 minutes of inactivity. Both transports accept messages up to 32 MiB (20 MiB decoded for image or subtitle uploads).

## Docker

Multi-arch images (`linux/amd64`, `linux/arm64`) are published to `ghcr.io/jaredtrent/jellyfin-mcp` and default to stdio:

```sh
docker run -i --rm \
  -e JELLYFIN_URL=http://YOUR_SERVER:8096 \
  -e JELLYFIN_API_KEY=your_api_key \
  ghcr.io/jaredtrent/jellyfin-mcp
```

If Jellyfin runs on the Docker host, set `JELLYFIN_URL` to `http://host.docker.internal:8096` on macOS and Windows or the host's LAN IP on Linux (`localhost` stays inside the container).

For a background HTTP container (or edit [`docker-compose.yml`](docker-compose.yml) and run `docker compose up -d`), pass `--http`, `--addr 0.0.0.0:8080`, and `HTTP_TOKEN` ([Environment Variables](#environment-variables)):

```sh
docker run -d --name jellyfin-mcp -p 8080:8080 \
  -e JELLYFIN_URL=http://YOUR_SERVER:8096 \
  -e JELLYFIN_API_KEY=your_api_key \
  -e HTTP_TOKEN=your_secret_token \
  ghcr.io/jaredtrent/jellyfin-mcp --http --addr 0.0.0.0:8080
```

Tags: `latest`, full CalVer (`2026.1219.1`), `YYYY.MMDD` (`2026.1219`), and `edge` and short commit SHAs from `main`.

## Configuration

Set credentials with environment variables and runtime behavior with command-line flags.

### Flags

Pass flags to `jellyfin-mcp`, or append them to `"args"` after `"@jaredtrent/jellyfin-mcp"` with `npx`:

| Flag | Description | Default |
|------|-------------|---------|
| `--toolsets` | Register only the named comma-separated toolset groups ([Toolsets](#toolsets)) | all |
| `--read-only` | Register only read-only tools and read actions of mixed tools, overriding `--toolsets` | off |
| `--disable-destructive` | Refuse destructive writes and admin changes while allowing other writes | off |
| `--http` | Serve Streamable HTTP instead of stdio | off |
| `--addr` | Set the HTTP listen address (with `--http`) | `127.0.0.1:8080` |
| `--http-token` | Set the HTTP bearer token, required beyond localhost (prefer `HTTP_TOKEN` to keep it out of the process list) | none |

<details>
<summary><b>Operations blocked by <code>--disable-destructive</code></b></summary>

Non-destructive writes (playlists, favorites, played state, library scans, and non-overwriting additions) keep working, while jellyfin-mcp refuses:

- **Media and metadata**: Item deletions, collection or item removals, metadata or image replacements, and video version merges or splits
- **Users and access**: Password or policy changes, user deletions, Quick Connect authorizations, device sign-outs, and API key creation or revocation
- **Plugins and Jellyfin state**: Plugin disables or uninstalls, backup restores, task trigger edits, task or recording cancellations, configuration updates, and restarts or shutdowns

</details>

### Environment Variables

MCP clients rarely forward your shell environment to stdio servers, so set these in the client's `env` block:

| Variable | Required | Default | Description |
|----------|----------|---------|-------------|
| `JELLYFIN_API_KEY` | Yes | none | API key from the Jellyfin dashboard |
| `JELLYFIN_URL` | No | placeholder URL | Jellyfin URL, such as `http://YOUR_SERVER:8096` (or `https://YOUR_SERVER:8920` with HTTPS). Always set this, because the default is a placeholder. |
| `HTTP_TOKEN` | No | none | Bearer token for `--http`, used in place of `--http-token` to keep the secret out of the process list |
| `JELLYFIN_USER_ID` | No | first administrator | User ID or username for user-scoped calls. Defaults to a user token's own user, or the first admin for an API key. |
| `TZ` | No | system time zone | IANA time zone (such as `America/New_York`) for today's date, date inputs, and result timestamps. Docker defaults to UTC, unknown zones fall back to UTC with a warning, and Windows uses the system zone. |

### Toolsets

The 25 tools form eight `<verb>-<noun>` groups (~8,450 context tokens total, including ~650 tokens of server instructions). `find-*` and `monitor-*` groups are strictly read-only. Older group names (`discovery`, `media`, `user`, `playback`, `content`, `analytics`, `admin`, `manage-server`, `livetv`) are still accepted:

| Toolset | Mode | Tools | Tokens | Covers |
|---------|------|-------|--------|--------|
| `find-media` | Read-only | 14 | ~3,000 | Search, library browsing, item details, recommendations, TV and music, catalog reports, and read-only views of playlists, metadata, subtitles, and images |
| `monitor-media` | Read-only | 2 | ~550 | Watch history, household play stats, and active playback sessions |
| `monitor-server` | Read-only | 7 | ~1,400 | Jellyfin health, storage, logs, activity, sessions, and read-only views of settings, tasks, backups, users, devices, plugins, and folders |
| `my-media` | Read + Write | 2 | ~650 | Favorites, ratings, played state, and playlists |
| `control-playback` | Read + Write | 2 | ~520 | Active playback sessions, playback startup, and remote transport control |
| `manage-media` | Read + Write | 5 | ~1,800 | Collections, metadata, video versions, subtitles, images, and library scans or refreshes |
| `admin-server` | Read + Write | 6 | ~2,250 | Jellyfin system info, users, library folders and item deletion, plugins, devices, API keys, tasks, backups, settings, and power |
| `live-tv` | Read + Write | 1 | ~300 | Channels, program guide, tuners, recordings, and DVR timers |

Register only what a role needs, such as `--toolsets find-media,control-playback` (~4,150 tokens with instructions). Over `--http`, `/mcp?toolsets=...&read_only=true` can narrow (never widen) startup flags on each connection, returning `400` on invalid values.

<details>
<summary><b>All 25 tools by toolset</b></summary>

Shared tools expose only the actions matching the active toolset. See [internal/server/tools](internal/server/tools) for full action lists and output schemas.

**`find-media` (read-only)**
- `jellyfin_libraries`: List media libraries and their IDs.
- `jellyfin_search`: Search media by title, or search people, studios, artists, and genres.
- `jellyfin_browse`: Filter items by library, genre, year, cast, rating, language, resolution, series grouping, or watch state.
- `jellyfin_get_item`: Get full item metadata, cast, codecs, ratings, provider IDs, chapters, and collections.
- `jellyfin_recommendations`: Get user suggestions, next-up and upcoming episodes, latest additions, and similar items.
- `jellyfin_item_extras`: Inspect playback diagnostics, special features, trailers, theme media, markers, and download links.
- `jellyfin_tv_shows`: Browse series, seasons, episodes, and next-up progress.
- `jellyfin_music`: Browse artists, album artists, and genres, and generate instant mixes.
- `jellyfin_analytics`: Report library counts, sizes, codecs, resolutions, duplicates, recent additions, and unplayed titles.
- `jellyfin_user_data`, `jellyfin_playlists`, `jellyfin_metadata`, `jellyfin_subtitles_lyrics`, `jellyfin_images`: Read favorites, playlists, provider metadata, subtitles, lyrics, and artwork (read-only actions).

**`monitor-media` (read-only)**
- `jellyfin_playback_stats`: Query verified watch history, played state by user, household top plays, and items unwatched by all users.
- `jellyfin_sessions`: List active playback sessions (with transcode details and remote IP) and resumable items.

**`monitor-server` (read-only)**
- `jellyfin_system_info`: Inspect Jellyfin version, health, storage, activity log, and server log files.
- `jellyfin_sessions`: List active playback sessions and resumable items.
- `jellyfin_server`, `jellyfin_users`, `jellyfin_devices`, `jellyfin_plugins`, `jellyfin_library_manage`: Inspect settings, backups, tasks, users, devices, API keys, plugins, and folders (read-only actions).

**`my-media` (read and write)**
- `jellyfin_user_data`: Read and update favorites, ratings, and played state.
- `jellyfin_playlists`: Create, inspect, rename, share, reorder, deduplicate, and delete playlists.

**`control-playback` (read and write)**
- `jellyfin_sessions`: List active playback sessions and resumable items.
- `jellyfin_playback`: Start playback (`PlayNow`, `PlayNext`, `PlayLast`) and control transport, seek, volume, tracks, UI navigation, and player messages.

**`manage-media` (read and write)**
- `jellyfin_collections`: Create and delete BoxSet collections, edit members, and list collections containing an item.
- `jellyfin_metadata`: Search online providers, edit single or batch metadata, and merge or split video versions.
- `jellyfin_subtitles_lyrics`: Read, search, preview, download, upload, and delete subtitles and lyrics, and list fallback fonts.
- `jellyfin_images`: List, fetch URLs for, download from providers, and upload item artwork.
- `jellyfin_library_manage`: List library folders, scan libraries or paths, and refresh item metadata (`list_folders`, `scan`, `refresh_item`).

**`admin-server` (read and write)**
- `jellyfin_system_info`: Inspect Jellyfin version, health, storage, activity log, and log files.
- `jellyfin_users`: Create, update, and delete users, and manage permissions and Quick Connect.
- `jellyfin_library_manage`: Run scans, refresh metadata, delete items, manage library folders, and browse the host filesystem.
- `jellyfin_plugins`: Install, configure, enable, disable, and uninstall plugins and repositories.
- `jellyfin_devices`: List, rename, and sign out playback devices, and create or revoke API keys.
- `jellyfin_server`: Read and update settings, create and restore backups, manage tasks and triggers, and restart or shut down Jellyfin.

**`live-tv` (read and write)**
- `jellyfin_live_tv`: Browse channels and the guide, inspect tuners, and manage DVR recordings, timers, and series rules.

</details>

### Access Control Examples

Combine `--toolsets`, `--read-only`, and `--disable-destructive` to match each user role:

```sh
jellyfin-mcp --toolsets find-media                              # Read-only discovery and reports
jellyfin-mcp --toolsets find-media,my-media,control-playback    # Household browse, play, and playlists
jellyfin-mcp --toolsets find-media,manage-media                 # Curation without server admin
jellyfin-mcp --toolsets monitor-server,monitor-media            # Read-only health and watch stats
jellyfin-mcp --disable-destructive                              # Full access without deletions or restarts
```

## MCP Capabilities

Beyond tools, jellyfin-mcp supports these MCP protocol features:

- **Structured output and annotations**: Every tool declares read-only, write, or destructive annotations. Sixteen query tools also define output schemas and return typed `structuredContent` alongside JSON text.
- **Resources**: Thirteen live `jellyfin://` URIs expose server state without a tool call, and 11 static `jellyfin://guides/*` URIs serve Jellyfin setup guides ([resources](internal/server/resources)).
- **Resource subscriptions**: Clients can subscribe to session resources (polled every 10s) and content resources (polled every 60s), polled only while a client is subscribed. Subscriptions end on disconnect over stdio or MCP 2026-07-28+, and after 30 minutes of inactivity on older stateful HTTP sessions unless kept alive with a request such as `ping`.
- **Prompts**: Nineteen prompt templates walk through multi-step tasks when selected in your client ([prompts](internal/server/prompts)).
- **Completions**: Prompt arguments and resource template URIs auto-complete genres and language codes from built-in lists, and library names, usernames, and IDs live from Jellyfin.
- **Logging**: Tool calls and durations log to stderr. jellyfin-mcp sends no deprecated MCP log notifications and doesn't advertise the logging capability.

<details>
<summary><b>All 13 live resources and 11 reference guides</b></summary>

Clients can attach or read any `jellyfin://` URI below directly as context:

**Live resources**
- `jellyfin://server/info`: Jellyfin name, version, ID, wizard state, and local address
- `jellyfin://libraries`: Media libraries with IDs, types, and folder paths
- `jellyfin://sessions`: Connected playback sessions and play state
- `jellyfin://sessions/now-playing`: Playback sessions currently playing media
- `jellyfin://users`: User accounts with admin status and last activity
- `jellyfin://resume`: Items with in-progress resume positions
- `jellyfin://next-up`: Next unwatched episodes for in-progress series
- `jellyfin://favorites`: Favorite items for the configured user
- `jellyfin://latest`: Recently added items across all libraries
- `jellyfin://recently-played`: Recently played items from verified playback
- `jellyfin://items/{itemId}`: Full metadata for a specific item
- `jellyfin://users/{userId}`: Account details and policy for a specific user
- `jellyfin://libraries/{libraryId}/latest`: Recently added items in one library

**Reference guides**
- `jellyfin://guides/transcoding`: Hardware transcoding by GPU, container GPU access, and encoding settings
- `jellyfin://guides/file-naming`: Naming conventions for movies, series, music, and books
- `jellyfin://guides/remote-access`: Reverse proxies, VPNs, port forwarding, and Known Proxies
- `jellyfin://guides/troubleshooting`: Failed scans, bad metadata, playback errors, lockouts, database issues, and logs
- `jellyfin://guides/library-setup`: Library types, storage layout, network shares, and container volumes
- `jellyfin://guides/docker`: Docker Compose, volumes, GPU passthrough, permissions, networking, and Jellyfin 12 upgrades
- `jellyfin://guides/users-and-access`: Accounts, library access, parental controls, and login lockouts
- `jellyfin://guides/plugins`: Plugin repositories, Jellyfin 12 compatibility, and common plugins
- `jellyfin://guides/migration`: Migration paths from Plex or Emby for libraries, metadata, watch history, and plugins
- `jellyfin://guides/performance`: Transcoding tuning, direct-play optimization, database storage, and cache tasks
- `jellyfin://guides/syncplay`: SyncPlay setup, supported players, permissions, and troubleshooting

</details>

<details>
<summary><b>All 19 prompts</b></summary>

Each prompt expands into step-by-step instructions naming the tools to call:

- `find-and-play`: Search by title and start playback on an active player
- `resume-watching`: List in-progress movies, episodes, and audio with resume positions
- `whats-new`: Review recent additions and next episodes to watch
- `movie-night`: Pick a movie from your library by genre and rating
- `music-listen`: Search by artist, album, or track and optionally start an instant mix
- `binge-watch`: Check series progress and queue the next episodes
- `fix-subtitles`: Find and download missing subtitles for a movie or episode
- `who-is-watching`: Show active playback sessions, viewers, and devices
- `troubleshoot`: Diagnose Jellyfin issues across logs, failed tasks, plugins, and health checks
- `bulk-metadata-fix`: Repair missing overviews, wrong years, missing genres, or mismatched items
- `subtitle-audit`: Audit a library for missing subtitles and download them in batches
- `library-report`: Compile counts, codecs, resolutions, unplayed titles, recent additions, and duplicates
- `duplicate-finder`: Locate duplicate files and optionally delete lower-quality copies
- `watch-history`: Review verified watch history for a user over a time window
- `codec-optimize`: Analyze media codecs and tune transcoding settings to reduce load
- `parental-controls`: Create a restricted account with library, rating, tag, and schedule limits
- `server-setup`: Review and adjust transcoding, networking, and general settings
- `library-health`: Check Jellyfin status, storage, tasks, plugins, logs, and backups
- `syncplay-help`: Set up or troubleshoot SyncPlay watch-together groups

</details>

## Troubleshooting

Expand the matching symptom if jellyfin-mcp doesn't appear, can't reach Jellyfin, or drops tools:

<details>
<summary><b>jellyfin-mcp doesn't appear in Claude Desktop</b></summary>

Set `command` to a full binary path (such as `/usr/local/bin/jellyfin-mcp`), then quit Claude Desktop completely (Command-Q on macOS, or from the system tray on Windows) rather than just closing the window. Check `~/Library/Logs/Claude/mcp-server-jellyfin-mcp.log` on macOS or `%APPDATA%\Claude\logs` on Windows for startup errors.

</details>

<details>
<summary><b>jellyfin-mcp can't reach Jellyfin (connection refused or TLS error)</b></summary>

Standard installs use `http://YOUR_SERVER:8096`; use `https://YOUR_SERVER:8920` only when HTTPS is enabled in Jellyfin. Inside Docker, `localhost` refers to the container itself, so use `http://host.docker.internal:8096` on macOS and Windows or the host's LAN IP on Linux.

</details>

<details>
<summary><b>macOS blocks the standalone binary on first launch</b></summary>

Browser downloads carry an Apple quarantine flag because the binary isn't notarized. Click Done, then run `xattr -d com.apple.quarantine /usr/local/bin/jellyfin-mcp`.

</details>

<details>
<summary><b>Smaller local models miss or miscall tools</b></summary>

All 25 tools take ~8,450 context tokens. Raise the model's context window to at least `16384` and register fewer tools with `--toolsets` or `/mcp?toolsets=find-media` ([Toolsets](#toolsets)).

</details>

<details>
<summary><b><code>go run</code> times out when the client starts</b></summary>

`go run` compiles on launch and requires `go` on the client's PATH. Use `npx -y @jaredtrent/jellyfin-mcp`, `go install`, or a prebuilt binary ([2. Install jellyfin-mcp](#2-install-jellyfin-mcp)).

</details>

To test credentials, schemas, and tool calls outside an MCP client, run MCP Inspector:

```sh
JELLYFIN_URL=http://YOUR_SERVER:8096 \
JELLYFIN_API_KEY=your_api_key \
npx @modelcontextprotocol/inspector jellyfin-mcp
```

## Notes

Keep four details in mind before deploying:

- **API key scope**: A Jellyfin API key carries full administrator access. Pair it with `--read-only` or `--toolsets` on shared setups ([Access Control Examples](#access-control-examples)). `Authorization` header auth works on every supported Jellyfin version with no server changes.
- **Network exposure**: Stdio is reachable only by the parent client process. `--http` refuses to bind beyond localhost without `HTTP_TOKEN` or `--http-token` ([Transport](#transport)).
- **Jellyfin 10.11 and 12.x**: Both are supported (older versions log a startup warning). Audio or subtitle language filters, series resolution filters, original-language fields, and item collection memberships require Jellyfin 12. Activity-log filters run server-side on 12 and scan the 2,000 newest entries locally on 10.11.
- **Static binary**: jellyfin-mcp is a single Go binary with no runtime dependencies. The npm package is a thin launcher for the same platform binary.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) to build from source, run the mock-backed test suite without a live Jellyfin server, or add a tool. Release history is in [CHANGELOG.md](CHANGELOG.md).

## License

Released under the [MIT License](LICENSE).

## AI Disclosure

AI tools helped write this project. Hard work went into SDK compliance, usability, and keeping the output helpful, accurate, and lean.
