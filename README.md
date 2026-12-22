# jellyfin-mcp

[![CI](https://github.com/jaredtrent/jellyfin-mcp/actions/workflows/ci.yml/badge.svg)](https://github.com/jaredtrent/jellyfin-mcp/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.26+-00ADD8.svg)](https://go.dev)
[![npm](https://img.shields.io/npm/v/@jaredtrent/jellyfin-mcp)](https://www.npmjs.com/package/@jaredtrent/jellyfin-mcp)

**jellyfin-mcp** is an MCP server for [Jellyfin](https://jellyfin.org). It can help you use, control, manage, troubleshoot, or administer just about anything on a Jellyfin server... by using AI.

_**MCP** ([Model Context Protocol](https://modelcontextprotocol.io/docs/2026-07-28/getting-started/intro)) is an open-source standard for connecting AI applications to external systems. Jellyfin is self-hosted software for media like video or music._

Ask for anything Jellyfin-related: pick a film you haven't seen for tonight, play a show on a TV, check and fix artwork, grab subtitles, troubleshoot playback issues, or just keep an eye on your server to make sure it runs well. jellyfin-mcp puts safety and permissions front and center for every tool call, has been tested extensively, and is customizable to the level of access you want to grant.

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

All 25 tools are enabled by default. Restrict what an AI client can see or change at startup, or narrow each HTTP connection individually:

- **Toolset scoping**: `--toolsets` and `/mcp?toolsets=...` register only the tool groups you name, dynamically stripping excluded actions from shared tools and hiding matching resources, prompts, and completions ([Toolsets](#toolsets), [Access Control Examples](#access-control-examples)).
- **Read-only mode**: `--read-only` and `/mcp?read_only=true` expose only read-only tools and the read actions of mixed tools within your active toolsets ([Flags](#flags)).
- **Destructive-action lock**: `--disable-destructive` refuses deletions, item removals, metadata or image edits/replacements, user/device/folder renames, restores, restarts, and admin changes while keeping additive writes ([Flags](#flags)).
- **Write confirmation**: High-impact writes trigger an MCP form-elicitation prompt (which `confirm=true` cannot bypass; unanswered prompts expire after 10 minutes on clients older than MCP 2026-07-28), or require a two-step `CONFIRMATION REQUIRED` preview before the server's confirmation ledger accepts a matching `confirm=true` retry within 10 minutes. Server instructions also tell the model to ask before ungated additive writes, and every tool declares `ReadOnlyHint` / `DestructiveHint` annotations for client permission prompts.
- **HTTP authentication**: `--http` refuses to bind beyond localhost unless `HTTP_TOKEN` or `--http-token` is set ([Transport](#transport)).

## Setup

You need an MCP client and Jellyfin 10.11 or 12.x ([Notes](#notes)).

### 1. Get a Jellyfin API Key

Create a dedicated key in Jellyfin so you can revoke it independently:

1. Open Dashboard > Advanced > API Keys in the Jellyfin web interface.
2. Select +, name the key (for example, `MCP`), and copy it.

> **Permission note:** A dashboard API key carries full Jellyfin administrator privileges (and `JELLYFIN_USER_ID` only sets the default user context, not an access boundary). On shared, household, or untrusted setups, pair it with `--toolsets`, `--read-only`, or `--disable-destructive` ([Access Control Examples](#access-control-examples)), or supply a non-admin user's access token in `JELLYFIN_API_KEY`.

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

For a standalone binary install, set `"command"` to its full path (such as `"/usr/local/bin/jellyfin-mcp"` or `"C:\\Tools\\jellyfin-mcp\\jellyfin-mcp.exe"`) and omit the `npx` arguments.

To restrict toolsets or permissions ([Toolsets](#toolsets), [Flags](#flags)), pass each flag and value as a separate string in `"args"` (never inside `"command"`):

```json
"args": ["-y", "@jaredtrent/jellyfin-mcp", "--toolsets", "find-media,control-playback"]
```

Or with the standalone binary:

```json
"args": ["--toolsets", "find-media,control-playback"]
```

Pick your client for specific setup and permission steps:

<details>
<summary><b>Claude Desktop</b></summary>

Claude Desktop doesn't load your shell PATH, so use the standalone binary's full path:

1. Choose Claude > Settings… > Developer > Edit Config.
2. Add jellyfin-mcp (double backslashes on Windows, such as `"C:\\Tools\\jellyfin-mcp\\jellyfin-mcp.exe"`). Add an optional `"args"` array to scope toolsets or permissions:

   ```json
   {
     "mcpServers": {
       "jellyfin-mcp": {
         "command": "/usr/local/bin/jellyfin-mcp",
         "args": ["--disable-destructive"],
         "env": {
           "JELLYFIN_URL": "http://YOUR_SERVER:8096",
           "JELLYFIN_API_KEY": "your_api_key"
         }
       }
     }
   }
   ```

3. Quit Claude Desktop completely (Command-Q on macOS, or from the system tray on Windows) and reopen it. Closing the window leaves it running.
4. Click + in the message box, open Connectors, and check for jellyfin-mcp ([Troubleshooting](#troubleshooting)). Under Connectors, you can set read-only tools to allow automatically while keeping approval prompts on write tools.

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

For a standalone binary, replace `npx -y @jaredtrent/jellyfin-mcp` with the binary name or path (such as `~/go/bin/jellyfin-mcp`). `-s user` registers across all projects. Pass `-e` flags *before* `--`, and place any jellyfin-mcp flags (`--toolsets find-media,control-playback`, `--read-only`, `--disable-destructive`) at the very end *after* `@jaredtrent/jellyfin-mcp` (putting them before `--` causes `claude mcp add` to reject them as unknown CLI options). Verify with `claude mcp list`.

</details>

<details>
<summary><b>ChatGPT</b></summary>

ChatGPT connects only to remote HTTPS MCP endpoints (not local `stdio` subprocesses) and expects OAuth 2.0 or an unauthenticated gateway URL rather than a static bearer-token field:

1. Run jellyfin-mcp in HTTP mode on loopback (`jellyfin-mcp --http --disable-destructive`, listening on `127.0.0.1:8080`) behind an HTTPS reverse proxy or OAuth MCP gateway (such as Cloudflare Access, MetaMCP, or an OAuth proxy that injects `Authorization: Bearer <HTTP_TOKEN>` when forwarding to jellyfin-mcp).
2. In ChatGPT on the web, open **Settings > Apps & Connectors**, enable **Developer Mode**, and add a custom MCP connector.
3. Set the **Server URL** to your HTTPS `/mcp` endpoint, appending `?toolsets=find-media` or `?toolsets=find-media,my-media&read_only=true` to narrow what ChatGPT can access ([Toolsets](#toolsets)).

Because the endpoint is internet-reachable, always scope the URL (or startup flags) to the minimum toolsets needed and avoid exposing `admin-server`.

</details>

<details>
<summary><b>Google Antigravity</b></summary>

Add jellyfin-mcp to `~/.gemini/config/mcp_config.json` (`%USERPROFILE%\.gemini\config\mcp_config.json` on Windows), or inspect MCP servers in the app under **Plugins > Installed > MCP Servers**:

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

Append `"--toolsets", "find-media,control-playback"`, `"--read-only"`, or `"--disable-destructive"` to `"args"` to restrict access. To connect to a running tokenless `--http` instance on localhost instead, set `"url": "http://127.0.0.1:8080/mcp?toolsets=find-media"` in place of `"command"` and `"args"`.

</details>

<details>
<summary><b>VS Code and GitHub Copilot</b></summary>

Search `@mcp jellyfin-mcp` in the VS Code Extensions view to install from the [MCP Registry](https://registry.modelcontextprotocol.io/); VS Code prompts for your URL and API key on start. Registry installs enable all toolsets by default—to add `--toolsets`, `--read-only`, or `--disable-destructive`, run **MCP: Open User Configuration** (or open `.vscode/mcp.json`) afterward and append them to `"args"`.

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

VS Code natively supports MCP form elicitation, so high-impact writes display an interactive confirmation dialog before executing.

</details>

<details>
<summary><b>Cursor and Windsurf</b></summary>

Add the standard `mcpServers` JSON block above to `~/.cursor/mcp.json` (or `.cursor/mcp.json` in a workspace) for Cursor, or to `~/.codeium/windsurf/mcp_config.json` for Windsurf, appending any `--toolsets`, `--read-only`, or `--disable-destructive` flags to `"args"`.

Windsurf caps total active MCP tools across all connected servers (typically 100 tools). If you run several MCP servers, pass `"--toolsets", "find-media,control-playback"` (16 tools) or `"--toolsets", "find-media"` (14 tools) instead of loading all 25.

</details>

<details>
<summary><b>Codex and Gemini CLI</b></summary>

For OpenAI Codex, add to `~/.codex/config.toml` (append any `--toolsets`, `--read-only`, or `--disable-destructive` flags to `args`):

```toml
[mcp_servers.jellyfin-mcp]
command = "npx"
args = ["-y", "@jaredtrent/jellyfin-mcp"]
env = { JELLYFIN_URL = "http://YOUR_SERVER:8096", JELLYFIN_API_KEY = "your_api_key" }
```

For Gemini CLI, add the standard `mcpServers` JSON block above to `~/.gemini/settings.json` and append permission flags to `"args"`. Prefer `--toolsets` over Gemini CLI's client-side `includeTools` / `excludeTools`, because `--toolsets` also narrows multi-action tool schemas on the server and cuts token usage.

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

For a standalone binary, set `"command": ["jellyfin-mcp"]`. OpenCode's schema has no separate `"args"` key (and uses `"environment"`, not `"env"`), so append any permission flags directly inside `"command"`:

```json
"command": ["npx", "-y", "@jaredtrent/jellyfin-mcp", "--toolsets", "find-media,control-playback"]
```

</details>

<details>
<summary><b>Open WebUI</b></summary>

Start jellyfin-mcp in HTTP mode ([Transport](#transport) or [Docker](#docker); pass `--disable-destructive` at server startup if desired), then connect Open WebUI 0.6.31+:

1. Go to Admin Panel > Settings > Tools > Integrations, and select + next to External Tool Servers.
2. Set **Type** to `MCP Streamable HTTP`.
3. Set **URL** to `http://YOUR_HOST:8080/mcp` (or narrow per connection with `?toolsets=find-media` or `?toolsets=find-media,my-media&read_only=true`; see [Toolsets](#toolsets)), set **Auth** to `Bearer` with your HTTP token, and save.
4. Enable jellyfin-mcp in each chat under Integrations > Tools, or attach differently scoped URLs to model presets in Workspace > Models (for example, a read-only household preset and an admin preset backed by the same jellyfin-mcp process).

All 25 tools take ~8,450 context tokens (including ~650 tokens of server instructions). For smaller local models, set `num_ctx` to at least `16384` and scope URLs with `?toolsets=...` (`find-media` takes ~3,650 tokens including instructions) rather than enabling client-side Tool Search.

</details>

<details>
<summary><b>MetaMCP</b></summary>

MetaMCP's container includes `npx`, so run jellyfin-mcp over stdio with the standard `mcpServers` JSON block above (append `"--toolsets", "find-media,monitor-media"`, `"--read-only"`, or `"--disable-destructive"` to `"args"` to scope tools; see [Toolsets](#toolsets)).

To connect over HTTP instead ([Transport](#transport)), run `HTTP_TOKEN=your_secret_token jellyfin-mcp --http` on the host and point MetaMCP at `http://host.docker.internal:8080/mcp` (on Linux, add `--addr 0.0.0.0:8080` and use the host's LAN IP). Multiple MetaMCP endpoints or namespaces can share that single process by appending different `?toolsets=...` or `&read_only=true` query parameters to `/mcp`.

</details>

### 4. Try Asking

Verify the connection with a read-only question, then try a task:

- `"What libraries do I have?"`
- `"Pick a thriller or sci-fi movie I haven't seen that's under two hours."`
- `"Play the next episode of Severance on the living room TV."`
- `"Do I have any duplicate movies, or recent additions missing English subtitles?"`
- `"Why did the stream on the living room TV just buffer?"`

## Transport

jellyfin-mcp supports both standard MCP transports:

| Transport | Flag | Best fit |
|-----------|------|----------|
| stdio | none (default) | Local clients that spawn a subprocess (Claude Desktop, Claude Code, Google Antigravity, VS Code, Cursor, OpenCode) |
| Streamable HTTP | `--http` | Remote or containerized deployments and URL-based clients (Open WebUI, ChatGPT, MetaMCP) |

Over **Streamable HTTP**, jellyfin-mcp serves `/mcp` (two-way streaming) and `/health` (`{"status":"ok"}`):

```sh
jellyfin-mcp --http                                                   # Localhost only (127.0.0.1:8080)
HTTP_TOKEN=your_secret_token jellyfin-mcp --http --addr 0.0.0.0:8080  # Non-localhost (token required)
```

Append `?toolsets=find-media,...` and/or `?read_only=true` (`1`/`0`/`true`/`false`) to `/mcp` to narrow a client's connection without running separate processes ([Toolsets](#toolsets)). Query parameters can only narrow—never widen—startup flags. Only `toolsets` and `read_only` (underscore) are accepted on `/mcp`; unknown keys such as `read-only` or `disable_destructive` return `400 Bad Request` (`--disable-destructive` is set at server startup).

Clients on MCP 2026-07-28 or later send independent requests with no session. Older clients get a session that expires after 30 minutes of inactivity. Both transports accept messages up to 32 MiB (20 MiB decoded for image or subtitle uploads).

## Docker

Multi-arch images (`linux/amd64`, `linux/arm64`) are published to `ghcr.io/jaredtrent/jellyfin-mcp` and default to stdio:

```sh
docker run -i --rm \
  -e JELLYFIN_URL=http://YOUR_SERVER:8096 \
  -e JELLYFIN_API_KEY=your_api_key \
  ghcr.io/jaredtrent/jellyfin-mcp
```

If Jellyfin runs on the Docker host, set `JELLYFIN_URL` to `http://host.docker.internal:8096` on macOS and Windows or the host's LAN IP on Linux (`localhost` stays inside the container).

For a background HTTP container (or edit [`docker-compose.yml`](docker-compose.yml) and run `docker compose up -d`), pass `--http`, `--addr 0.0.0.0:8080`, and `HTTP_TOKEN` ([Environment Variables](#environment-variables)). Append `--toolsets`, `--read-only`, or `--disable-destructive` after the image name (or under `command:` in `docker-compose.yml`) to set baseline container permissions:

```sh
docker run -d --name jellyfin-mcp -p 8080:8080 \
  -e JELLYFIN_URL=http://YOUR_SERVER:8096 \
  -e JELLYFIN_API_KEY=your_api_key \
  -e HTTP_TOKEN=your_secret_token \
  ghcr.io/jaredtrent/jellyfin-mcp --http --addr 0.0.0.0:8080 --disable-destructive
```

Tags: `latest`, full CalVer (`2026.1219.1`), `YYYY.MMDD` (`2026.1219`), and `edge` and short commit SHAs from `main`.

## Configuration

Set credentials with environment variables and runtime behavior with command-line flags (or `/mcp` query parameters in HTTP mode).

### Flags

Pass flags to `jellyfin-mcp`, or append them as separate strings in `"args"` (or `"command"` in OpenCode; see [3. Connect Your MCP Client](#3-connect-your-mcp-client)):

| Flag | HTTP `/mcp` query equivalent | Description | Default |
|------|------------------------------|-------------|---------|
| `--toolsets` | `?toolsets=find-media,...` | Register only the named comma-separated toolset groups ([Toolsets](#toolsets)) | all |
| `--read-only` | `?read_only=true` | Strip write tools and write actions from the active toolsets, exposing only read-only tools and read actions | off |
| `--disable-destructive` | *startup flag only* | Refuse destructive writes, overwrites, and admin changes while allowing additive writes | off |
| `--http` | — | Serve Streamable HTTP instead of stdio | off |
| `--addr` | — | Set the HTTP listen address (with `--http`) | `127.0.0.1:8080` |
| `--http-token` | — | Set the HTTP bearer token, required beyond localhost (prefer `HTTP_TOKEN` to keep it out of the process list) | none |

<details>
<summary><b>Operations blocked by <code>--disable-destructive</code></b></summary>

Additive and operational writes—creating, renaming, or sharing playlists and adding items; creating collections and adding items; marking favorites, ratings, or played state; remote playback controls; subtitle downloads and uploads, non-overwriting lyric or image downloads and uploads, and image reordering; creating Live TV timers; creating users; installing new plugins; and running library scans or non-replacing item refreshes—keep working, while jellyfin-mcp refuses:

- **Media, playlists, and metadata**: Item deletions, playlist or collection deletions and entry removals/reordering (`remove_items`, `move_item`, `deduplicate`, `unshare`, or setting `is_public=false`), manual or provider metadata edits and replacements (`update`, `batch_update`, `apply`, `content_type`, replacing refreshes), subtitle/lyric/image deletions, overwriting existing lyrics or occupied single-slot artwork, played-state resets (`mark_unplayed`, `set_user_data`), and video version merges or splits
- **Users, folders, and access**: Password, policy, or user-config changes, user deletions, user/device/library-folder renames, library folder or path removals and option changes, Quick Connect authorizations, device sign-outs, and API key creation or revocation
- **Plugins, DVR, and Jellyfin state**: Plugin disables, uninstalls, version-replacing upgrades, install cancellations, config edits, or repository changes, backup restores, stopping tasks or editing task triggers, DVR recording deletions and timer updates or cancellations, server configuration updates, and restarts or shutdowns

*Tip:* If you want metadata and artwork curation **without** media file deletion or server administration, use `--toolsets find-media,manage-media` without `--disable-destructive`: `manage-media` limits `jellyfin_library_manage` to `list_folders`, `scan`, and `refresh_item` (`delete_item` requires `admin-server`), whereas `--disable-destructive` also blocks metadata edits.

</details>

### Environment Variables

MCP clients rarely forward your shell environment to stdio servers, so set these in the client's `env` block (or `"environment"` in OpenCode):

| Variable | Required | Default | Description |
|----------|----------|---------|-------------|
| `JELLYFIN_API_KEY` | Yes | none | API key from the Jellyfin dashboard (full admin scope), or a Jellyfin user access token (restricted by Jellyfin to that user's libraries and permissions) |
| `JELLYFIN_URL` | No | placeholder URL | Jellyfin URL, such as `http://YOUR_SERVER:8096` (or `https://YOUR_SERVER:8920` with HTTPS). Always set this, because the default is a placeholder. |
| `HTTP_TOKEN` | No | none | Bearer token for `--http`, used in place of `--http-token` to keep the secret out of the process list |
| `JELLYFIN_USER_ID` | No | token's user, or first admin | Default user ID or username for user-scoped calls (watch state, favorites, recommendations). Convenience default only—with an admin API key, tools still accept `user_id` for other users unless restricted via `--toolsets` or a user token. |
| `TZ` | No | system time zone | IANA time zone (such as `America/New_York`) for today's date, date inputs, and result timestamps. Docker defaults to UTC, unknown zones fall back to UTC with a warning, and Windows uses the system zone. |

### Toolsets

The 25 unique tools are organized into eight `<verb>-<noun>` groups (~8,450 context tokens when all 25 are loaded, including ~650 tokens of server instructions). `find-*` and `monitor-*` groups are strictly read-only.

Twelve multi-action tools are shared across groups (so the per-group counts below total 39 projections rather than 25): when a shared tool is loaded only through a read-only or curation group, its JSON Schema `action` enum is narrowed server-side to expose only the actions permitted by that group. Live resources, prompts, and completions are filtered to match the active toolsets as well. Older group names (`discovery`, `media`, `user`, `playback`, `content`, `analytics`, `admin`, `manage-server`, `livetv`) are still accepted:

| Toolset | Mode | Tools | Tool Tokens* | Covers |
|---------|------|-------|--------------|--------|
| `find-media` | Read-only | 14 | ~3,000 | Search, library browsing, item details, recommendations, TV and music, catalog reports, and read-only views of playlists, metadata, subtitles, and images |
| `monitor-media` | Read-only | 2 | ~550 | Watch history, household play stats, and active playback sessions |
| `monitor-server` | Read-only | 7 | ~1,400 | Jellyfin health, storage, logs, activity, sessions, and read-only views of settings, tasks, backups, users, devices, plugins, and folders |
| `my-media` | Read + Write | 2 | ~650 | Favorites, ratings, played state, and playlists |
| `control-playback` | Read + Write | 2 | ~520 | Active playback sessions, playback startup, and remote transport control |
| `manage-media` | Read + Write | 5 | ~1,800 | Collections, metadata, video versions, subtitles, images, and library scans or refreshes (no item deletion or folder admin) |
| `admin-server` | Read + Write | 6 | ~2,250 | Jellyfin system info, users, library folders and item deletion, plugins, devices, API keys, tasks, backups, settings, and power |
| `live-tv` | Read + Write | 1 | ~300 | Channels, program guide, tuners, recordings, and DVR timers |

*\*`Tool Tokens` excludes ~650 tokens of server instructions sent once per connection (for example, `find-media` alone totals ~3,650 tokens; `find-media,control-playback` totals ~4,150 tokens). Combining groups that share tools deduplicates overlapping schemas.*

Over `--http`, `/mcp?toolsets=...&read_only=true` narrows (never widens) the server's startup flags on each connection, returning `400` on unknown toolset names or unsupported query keys.

<details>
<summary><b>All 25 tools by toolset</b></summary>

Shared tools expose only the actions matching the active toolsets. See [internal/server/tools](internal/server/tools) for full action lists and output schemas.

**`find-media` (Read-only)**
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

**`monitor-media` (Read-only)**
- `jellyfin_playback_stats`: Query verified watch history, played state by user, household top plays, and items unwatched by all users.
- `jellyfin_sessions`: List active playback sessions (with transcode details and remote IP) and resumable items.

**`monitor-server` (Read-only)**
- `jellyfin_system_info`: Inspect Jellyfin version, health, storage, activity log, and server log files.
- `jellyfin_sessions`: List active playback sessions and resumable items.
- `jellyfin_server`, `jellyfin_users`, `jellyfin_devices`, `jellyfin_plugins`, `jellyfin_library_manage`: Inspect settings, backups, tasks, users, devices, API keys, plugins, and folders (read-only actions).

**`my-media` (Read + Write)**
- `jellyfin_user_data`: Read and update favorites, ratings, and played state.
- `jellyfin_playlists`: Create, inspect, rename, share, reorder, deduplicate, and delete playlists.

**`control-playback` (Read + Write)**
- `jellyfin_sessions`: List active playback sessions and resumable items.
- `jellyfin_playback`: Start playback (`PlayNow`, `PlayNext`, `PlayLast`) and control transport, seek, volume, tracks, UI navigation, and player messages.

**`manage-media` (Read + Write)**
- `jellyfin_collections`: Create and delete BoxSet collections, edit members, and list collections containing an item.
- `jellyfin_metadata`: Search online providers, edit single or batch metadata, and merge or split video versions.
- `jellyfin_subtitles_lyrics`: Read, search, preview, download, upload, and delete subtitles and lyrics, and list fallback fonts.
- `jellyfin_images`: List, fetch URLs for, download from providers, and upload item artwork.
- `jellyfin_library_manage`: List library folders, scan libraries or paths, and refresh item metadata (`list_folders`, `scan`, `refresh_item` only).

**`admin-server` (Read + Write)**
- `jellyfin_system_info`: Inspect Jellyfin version, health, storage, activity log, and log files.
- `jellyfin_users`: Create, update, and delete users, and manage permissions and Quick Connect.
- `jellyfin_library_manage`: Run scans, refresh metadata, delete items, manage library folders, and browse the host filesystem.
- `jellyfin_plugins`: Install, configure, enable, disable, and uninstall plugins and repositories.
- `jellyfin_devices`: List, rename, and sign out playback devices, and create or revoke API keys.
- `jellyfin_server`: Read and update settings, create and restore backups, manage tasks and triggers, and restart or shut down Jellyfin.

**`live-tv` (Read + Write)**
- `jellyfin_live_tv`: Browse channels and the guide, inspect tuners, and manage DVR recordings, timers, and series rules.

</details>

### Access Control Examples

Pick a flag combination that matches the role (`--disable-destructive` is needed only when active write groups include `my-media`, `manage-media`, `live-tv`, or `admin-server`):

| Role | Flags |
|------|-------|
| Read-only discovery and reports | `--toolsets find-media` |
| Household browse, playback, and personal playlists | `--toolsets find-media,my-media,control-playback` |
| Household browse and playback (protecting shared playlists and watch history from resets) | `--toolsets find-media,my-media,control-playback --disable-destructive` |
| Library curation (metadata, artwork, subtitles, scans; no file deletion or admin) | `--toolsets find-media,manage-media` |
| Read-only server health and household watch stats | `--toolsets monitor-server,monitor-media` |
| Live TV guide browsing without DVR edits | `--toolsets live-tv --read-only` |
| Full toolsets without deletions, overwrites, or restarts | `--disable-destructive` |

Apply any profile in whichever format your client or deployment uses (illustrated with the household profile):

- **Standard `mcpServers` JSON (`npx`)**:
  ```json
  "args": ["-y", "@jaredtrent/jellyfin-mcp", "--toolsets", "find-media,my-media,control-playback"]
  ```
- **Standard `mcpServers` JSON (standalone binary)**:
  ```json
  "args": ["--toolsets", "find-media,my-media,control-playback"]
  ```
- **OpenCode (`opencode.json`)**:
  ```json
  "command": ["npx", "-y", "@jaredtrent/jellyfin-mcp", "--toolsets", "find-media,my-media,control-playback"]
  ```
- **Claude Code CLI**:
  ```sh
  claude mcp add -s user jellyfin-mcp -e JELLYFIN_URL=... -e JELLYFIN_API_KEY=... \
    -- npx -y @jaredtrent/jellyfin-mcp --toolsets find-media,my-media,control-playback
  ```
- **Docker Compose (`command:`)**:
  ```yaml
  command: ["--http", "--addr", "0.0.0.0:8080", "--disable-destructive"]
  ```
- **Streamable HTTP client URL** *(narrows a running `--http` server per client)*:
  ```text
  http://YOUR_HOST:8080/mcp?toolsets=find-media,my-media,control-playback
  http://YOUR_HOST:8080/mcp?toolsets=find-media,live-tv&read_only=true
  ```

## MCP Capabilities

Beyond tools, jellyfin-mcp supports these MCP protocol features:

- **Structured output and annotations**: Every tool declares read-only, write, or destructive annotations (automatically updating to `ReadOnlyHint: true` on read-only projections and `DestructiveHint: false` under `--disable-destructive`). Sixteen tools also define output schemas and return typed `structuredContent` alongside JSON text.
- **Resources**: Thirteen live `jellyfin://` URIs expose server state without a tool call (registered only when their backing toolset is active), and 11 static `jellyfin://guides/*` URIs serve Jellyfin setup guides ([resources](internal/server/resources)).
- **Resource subscriptions**: Clients can subscribe to session resources (polled every 10s) and content resources (polled every 60s), polled only while a client is subscribed. Subscriptions end on disconnect over stdio or MCP 2026-07-28+, and after 30 minutes of inactivity on older stateful HTTP sessions unless kept alive with a request such as `ping`.
- **Prompts**: Nineteen prompt templates walk through multi-step tasks when selected in your client, filtered to those whose required tools and write permissions are enabled ([prompts](internal/server/prompts)).
- **Completions**: Prompt arguments and resource template URIs auto-complete genres and language codes from built-in lists, and library names, usernames, and IDs live from Jellyfin when the corresponding tools are loaded.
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

- **API key scope**: A Jellyfin API key carries full administrator access; use a user access token or pair an API key with `--read-only`, `--disable-destructive`, or `--toolsets` on shared setups ([Access Control Examples](#access-control-examples)). `Authorization` header auth works on every supported Jellyfin version with no server changes.
- **Network exposure**: Stdio is reachable only by the parent client process. `--http` refuses to bind beyond localhost without `HTTP_TOKEN` or `--http-token` ([Transport](#transport)).
- **Jellyfin 10.11 and 12.x**: Both are supported (older versions log a startup warning). Audio or subtitle language filters, series resolution filters, original-language fields, and item collection memberships require Jellyfin 12. Activity-log filters run server-side on 12 and scan the 2,000 newest entries locally on 10.11.
- **Static binary**: jellyfin-mcp is a single Go binary with no runtime dependencies. The npm package is a thin launcher for the same platform binary.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) to build from source, run the mock-backed test suite without a live Jellyfin server, or add a tool. Release history is in [CHANGELOG.md](CHANGELOG.md).

## License

Released under the [MIT License](LICENSE).

## AI Disclosure

AI tools helped write this project's code. Hard work went into SDK compliance, usability, and keeping the output helpful, accurate, and lean.
