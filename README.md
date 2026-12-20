# jellyfin-mcp

[![CI](https://github.com/jaredtrent/jellyfin-mcp/actions/workflows/ci.yml/badge.svg)](https://github.com/jaredtrent/jellyfin-mcp/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.26+-00ADD8.svg)](https://go.dev)
[![npm](https://img.shields.io/npm/v/@jaredtrent/jellyfin-mcp)](https://www.npmjs.com/package/@jaredtrent/jellyfin-mcp)

jellyfin-mcp connects an AI assistant to your [Jellyfin](https://jellyfin.org) server, so you can ask about your library and manage it in plain language. The assistant answers from what you actually own and acts on your server, whether you're deciding what to watch, keeping the library in order, or looking after the server itself.

Ask for anything you'd otherwise click through Jellyfin to find or do. For example, the assistant can recommend a film you haven't seen for tonight, start the next episode on the living room TV, fix a poster that matched the wrong movie, find subtitles for a new download, or read the logs to work out why a stream keeps buffering. Anything that changes your server, such as a delete or a restart, waits for your confirmation.

It works with Claude Desktop, Claude Code, VS Code, Open WebUI, and other MCP clients, through 25 tools, 13 live resources, and 19 guided workflows.

jellyfin-mcp is a fan project. It isn't associated with the Jellyfin project or its team.

**[Setup](#setup)** · **[Transport](#transport)** · **[Options](#options)** · **[MCP capabilities](#mcp-capabilities)** · **[Caveats](#caveats)**

## What It Does

- **Find and play media**: Search the library and start playback on any connected client.
- **Browse and filter**: Narrow by genre, year, studio, actor, rating, language, video resolution, played status, and more.
- **Recommend**: Suggest titles from your own library, never from an external site.
- **Control playback**: Play, pause, seek, stop, set the volume, and skip on any device.
- **Manage playlists and collections**: Create, edit, and deduplicate playlists and box sets.
- **Play music**: Browse artists, albums, and genres, and build an instant mix.
- **Find subtitles**: Search, download, and audit a library for missing subtitles.
- **Fix metadata**: Correct titles, genres, ratings, and images, in batches or one item at a time, and re-identify items.
- **Troubleshoot the server**: Read the server log, find failed tasks, and diagnose playback problems.
- **Administer the server**: Manage users, library scans, scheduled tasks, plugins, devices, and backups.
- **Report on the library**: Watch history, codec and resolution reports, duplicate detection, and library statistics.
- **Live TV and DVR**: Guide data, channels, recordings, and series timers.
- **SyncPlay help**: A guide and a prompt for setting up and troubleshooting watch-together groups.

### Built-in Knowledge

Eleven reference guides give the assistant checked answers on Jellyfin setup and troubleshooting: transcoding, Docker, file naming, remote access, migrating from Plex or Emby, performance tuning, and more. See [resources](internal/server/resources) for the list.

### Safety Controls

- **Read-only mode**: `--read-only` exposes only read-only tools and the read actions of mixed tools.
- **No destructive actions**: `--disable-destructive` refuses deletes, removals, metadata or image replacements, restores, plugin disables and uninstalls, restarts, shutdowns, revocations, cancellations, version merges and splits, Quick Connect authorizations, API key creation, and password, policy, trigger, and configuration changes, while every other action keeps working.
- **Toolset scoping**: `--toolsets` (and `/mcp?toolsets=...` over HTTP) exposes only the tool groups you name.
- **Confirmation**: Destructive and high-impact changes confirm with you before they run. A client that supports MCP form elicitation shows a confirmation form. Any other client receives a warning that the assistant presents, and the assistant repeats the call with `confirm=true` only after you agree. On a client older than MCP 2026-07-28, a form left unanswered for 10 minutes expires, and nothing is done. The assistant is also instructed to ask before any other write.
- **HTTP authentication**: The HTTP transport requires a bearer token whenever it listens beyond localhost.

### Prompts

Nineteen workflows, such as `movie-night`, `binge-watch`, `library-health`, `troubleshoot`, `duplicate-finder`, and `codec-optimize`, walk the assistant through a multi-step task. See [prompts](internal/server/prompts) for the full list.

## Setup

### 1. Get a Jellyfin API Key

1. Open the Jellyfin web interface.
2. Go to Dashboard > Advanced > API Keys.
3. Select + to create a key.
4. Name it, such as "MCP", and copy the key.

### 2. Install jellyfin-mcp

**macOS**: Open Terminal, paste these lines, and press Return. They download the build for your Mac's chip and put it in `/usr/local/bin`, asking once for your Mac password.

```sh
chip=$([ "$(uname -m)" = arm64 ] && echo apple-silicon || echo intel)
sudo mkdir -p /usr/local/bin
curl -fsSL "https://github.com/jaredtrent/jellyfin-mcp/releases/latest/download/jellyfin-mcp_macOS_$chip.tar.gz" | sudo tar -xz -C /usr/local/bin jellyfin-mcp
jellyfin-mcp --help
```

The last line prints the usage when the install worked. Run the same lines again to update to the newest release, and run `sudo rm /usr/local/bin/jellyfin-mcp` to uninstall.

**If you downloaded the archive in a browser instead**, macOS blocks the program the first time you or Claude run it, and shows a dialog that offers Move to Trash or Done. macOS does this for every downloaded program that Apple hasn't notarized, and jellyfin-mcp isn't notarized. Click Done, then clear the download flag in Terminal, using the path where you put the file:

```sh
xattr -d com.apple.quarantine /usr/local/bin/jellyfin-mcp
```

**Linux**: Paste these lines into a terminal. They download the build for your processor and put it in `/usr/local/bin`.

```sh
arch=$([ "$(uname -m)" = aarch64 ] && echo arm64 || echo x64)
curl -fsSL "https://github.com/jaredtrent/jellyfin-mcp/releases/latest/download/jellyfin-mcp_linux_$arch.tar.gz" | sudo tar -xz -C /usr/local/bin jellyfin-mcp
jellyfin-mcp --help
```

**Windows**: Download `jellyfin-mcp_windows_x64.zip` (or `jellyfin-mcp_windows_arm64.zip` on ARM) from [Releases](https://github.com/jaredtrent/jellyfin-mcp/releases/latest), extract `jellyfin-mcp.exe`, and move it to a folder you keep, such as `C:\Tools\jellyfin-mcp`. Note the full path; Claude needs it in the next step.

<details>
<summary>Other ways to run jellyfin-mcp</summary>

| Method | Command | Requirements |
|--------|---------|--------------|
| npx | `npx -y @jaredtrent/jellyfin-mcp` | [Node.js 16+](https://nodejs.org/) |
| Docker | `docker pull ghcr.io/jaredtrent/jellyfin-mcp` | [Docker](https://docs.docker.com/get-docker/) |
| Go install | `go install github.com/jaredtrent/jellyfin-mcp@latest` | [Go 1.26+](https://go.dev/dl/) |
| Go run | `go run github.com/jaredtrent/jellyfin-mcp@latest` | [Go 1.26+](https://go.dev/dl/) |

**npx** installs a compiled binary for your platform (macOS, Linux, or Windows on x64 and ARM64) and runs it directly.

**Docker** publishes a multi-arch image for `linux/amd64` and `linux/arm64` to GHCR. It runs the stdio transport by default; pass `--http` for Streamable HTTP. See the [Docker](#docker) section below.

**Go install** places the binary in `$GOPATH/bin`, usually `~/go/bin`, and builds the newest commit on the main branch. Use the full path, such as `/Users/you/go/bin/jellyfin-mcp`, in the client configurations below.

**Go run** needs no install step. Each launch resolves the latest version again and rebuilds, and that startup delay can make an MCP client time out. The client also needs `go` on its PATH. Install the binary for regular use.

</details>

### 3. Connect Your MCP Client

Pick the client you use and follow its steps. In every example, replace the URL and API key with yours: `http://YOUR_SERVER:8096` for a standard install, or `https://YOUR_SERVER:8920` only if you turned on HTTPS in Jellyfin.

#### Claude Desktop

1. Open the configuration file from Claude Desktop. On macOS, choose Claude > Settings… in the menu bar, open Developer, and click Edit Config.
2. Add the server. If the file is empty or holds only `{}`, replace its contents with this:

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

   If the file already has an `mcpServers` section, add the `"jellyfin-mcp": { … }` entry inside it, with a comma between it and the entry before it.

   Claude Desktop doesn't use your terminal's PATH, so `command` is the full path to the program. On Windows, give the path to `jellyfin-mcp.exe` with each backslash doubled, such as `"C:\\Tools\\jellyfin-mcp\\jellyfin-mcp.exe"`.
3. Quit Claude Desktop completely, with Claude > Quit Claude or Command-Q, and open it again. Closing the window leaves it running.
4. Check the connection: click + in the message box, point to Connectors, and look for jellyfin-mcp. Then ask Claude "What libraries do I have?"

If jellyfin-mcp doesn't appear, its log says why: `~/Library/Logs/Claude/mcp-server-jellyfin-mcp.log` on macOS, or the `logs` folder in `%APPDATA%\Claude` on Windows.

#### Claude Code

```sh
claude mcp add -s user jellyfin-mcp \
  -e JELLYFIN_URL=http://YOUR_SERVER:8096 \
  -e JELLYFIN_API_KEY=your_api_key \
  -- jellyfin-mcp
```

`-s user` adds the server to every project; without it, Claude Code adds it to the current project only. The server name comes before `-e`, which takes several values. `claude mcp list` then shows jellyfin-mcp as connected. If you installed with Go, use the full path, such as `~/go/bin/jellyfin-mcp`, in place of the last `jellyfin-mcp`.

#### VS Code

Install from the [GitHub MCP Registry](https://github.com/mcp/jaredtrent/jellyfin-mcp), or search `@mcp jellyfin-mcp` in the Extensions view in VS Code. VS Code prompts for your Jellyfin URL and API key when the server starts.

To add the server to `.vscode/mcp.json` by hand instead:

```json
{
  "servers": {
    "jellyfin-mcp": {
      "type": "stdio",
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

#### OpenCode

Add the server to `~/.config/opencode/opencode.json`, or to `opencode.json` in the project root:

```json
{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "jellyfin-mcp": {
      "type": "local",
      "command": ["jellyfin-mcp"],
      "enabled": true,
      "environment": {
        "JELLYFIN_URL": "http://YOUR_SERVER:8096",
        "JELLYFIN_API_KEY": "your_api_key"
      }
    }
  }
}
```

To run with Go instead of an installed binary, set `"command": ["go", "run", "github.com/jaredtrent/jellyfin-mcp@latest"]`.

#### Open WebUI

Start `jellyfin-mcp` in HTTP mode ([Transport](#transport) or [Docker](#docker)), then connect Open WebUI 0.6.31 or later directly over Streamable HTTP:

1. Open Admin Panel > Settings > Tools > Integrations, and select + next to External Tool Servers.
2. Switch **Type** from `OpenAPI` to `MCP Streamable HTTP`.
3. Set **URL** to `http://YOUR_HOST:8080/mcp` (or a scoped URL such as `http://YOUR_HOST:8080/mcp?toolsets=find-media`), set **Auth** to `Bearer` with your token, and save.
4. Turn on the server per chat under Integrations > Tools, or attach scoped URLs to presets in Workspace > Models.

All 25 tools use ~8,450 context tokens. For smaller local models, raise `num_ctx` to at least `16384` and scope connections with `?toolsets=...` (for example, `find-media` uses ~3,600 tokens) instead of turning on Open WebUI's client-side Tool Search.

#### MetaMCP

MetaMCP runs in Docker with `npx` installed, so the npm package runs the server over stdio with no HTTP setup:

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

With flags:

```json
{
  "mcpServers": {
    "jellyfin-mcp": {
      "command": "npx",
      "args": ["-y", "@jaredtrent/jellyfin-mcp", "--toolsets", "find-media,monitor-media"],
      "env": {
        "JELLYFIN_URL": "http://YOUR_SERVER:8096",
        "JELLYFIN_API_KEY": "your_api_key"
      }
    }
  }
}
```

To connect over HTTP instead:

1. Run `jellyfin-mcp` in HTTP mode on the host:

   ```sh
   JELLYFIN_URL=http://YOUR_SERVER:8096 \
   JELLYFIN_API_KEY=your_api_key \
   jellyfin-mcp --http --http-token your_secret_token
   ```

2. In the MetaMCP dashboard, add a Streamable HTTP server with the URL `http://host.docker.internal:8080/mcp` and the bearer token `your_secret_token`.

`host.docker.internal` reaches the host from inside Docker on macOS and Windows. On Linux, add `--addr 0.0.0.0:8080` and use the host's LAN address in place of `host.docker.internal`.

## Transport

jellyfin-mcp speaks both MCP transports. Use the one your client requires.

| Transport | Flag | When to use it |
|-----------|------|----------------|
| stdio | none, the default | Claude Desktop, Claude Code, OpenCode, and most clients that launch a local process |
| Streamable HTTP | `--http` | Open WebUI, MetaMCP in HTTP mode, or any client that connects to a URL |

Over **stdio**, the client starts `jellyfin-mcp` as a subprocess and talks to it on standard input and output. It needs no network setup and works with most clients.

Over **Streamable HTTP**, the server listens on an HTTP endpoint at `/mcp` that streams in both directions. Use it when the client can't run a local process, or when the server runs on a different machine from the client. Clients can also append `?toolsets=find-media,...` and `?read_only=true` to `/mcp` to narrow the tools exposed on a connection without running separate server processes (see [Toolsets](#toolsets)).

```sh
# Start in HTTP mode on localhost
jellyfin-mcp --http

# Listen on all interfaces with auth (required for non-localhost)
jellyfin-mcp --http --addr 0.0.0.0:8080 --http-token your_secret_token
```

The endpoint serves clients on every supported MCP protocol version. A client on protocol 2026-07-28 or later sends each request on its own, with no session. An older client gets a session, which times out after 30 minutes of inactivity. The HTTP server also answers `/health` with `{"status":"ok"}` for monitoring and load balancer checks. On either transport a message is limited to 32 MiB, which fits an image or subtitle upload of up to 20 MiB decoded.

## Docker

The GitHub Container Registry holds a multi-arch image for `linux/amd64` and `linux/arm64` at `ghcr.io/jaredtrent/jellyfin-mcp`. It runs the stdio transport by default, so an MCP client can start it as a subprocess:

```sh
docker run -i --rm \
  -e JELLYFIN_URL=http://YOUR_SERVER:8096 \
  -e JELLYFIN_API_KEY=your_api_key \
  ghcr.io/jaredtrent/jellyfin-mcp
```

If Jellyfin runs on the same machine, use `http://host.docker.internal:8096` on macOS and Windows, or the host's LAN address on Linux; `localhost` inside a container reaches only the container itself.

**Streamable HTTP in Docker**: Pass `--http --addr 0.0.0.0:8080` and a bearer token to serve the MCP endpoint at `/mcp` and a health check at `/health`:

```sh
docker run -d --name jellyfin-mcp -p 8080:8080 \
  -e JELLYFIN_URL=http://YOUR_SERVER:8096 \
  -e JELLYFIN_API_KEY=your_api_key \
  -e HTTP_TOKEN=your_secret_token \
  ghcr.io/jaredtrent/jellyfin-mcp --http --addr 0.0.0.0:8080
```

A bearer token is required when the server binds an address other than localhost, so always set `HTTP_TOKEN` or pass `--http-token`. Point the MCP client at `http://<host>:8080/mcp` and send `Authorization: Bearer your_secret_token`.

**Docker Compose**: The repository includes a [`docker-compose.yml`](docker-compose.yml) to edit. Set the Jellyfin URL, the API key, and the token, and `TZ` to give the server your time zone, then run `docker compose up -d`. The compose file runs the server in HTTP mode and passes the token in the `HTTP_TOKEN` environment variable.

Image tags: `latest` is the newest release, a release also gets its full version, such as `2026.603.1`, and its `MAJOR.MINOR`, and `edge` is the latest build from `main`.

## Options

### Flags

| Flag | Description | Default |
|------|-------------|---------|
| `--toolsets` | Comma-separated toolset groups to register | all |
| `--read-only` | Expose only read-only tools and the read actions of mixed tools; no writes, deletes, or other changes | off |
| `--disable-destructive` | Refuse destructive actions (deletes, removals, metadata or image replacements, restores, plugin disables and uninstalls, restarts, shutdowns, revocations, cancellations, version merges and splits, Quick Connect authorizations, API key creation, and password, policy, trigger, and configuration changes) and allow every other write | off |
| `--http` | Serve Streamable HTTP instead of stdio | off |
| `--addr` | HTTP listen address | `127.0.0.1:8080` |
| `--http-token` | Bearer token for HTTP authentication, required when listening beyond localhost. The `HTTP_TOKEN` environment variable supplies it instead. | none |

### Environment Variables

| Variable | Required | Description |
|----------|----------|-------------|
| `JELLYFIN_API_KEY` | Yes | The API key from the Jellyfin dashboard |
| `JELLYFIN_URL` | No | The server URL, such as `http://YOUR_SERVER:8096`, or `https://YOUR_SERVER:8920` if HTTPS is turned on. The default is a placeholder, so set it. |
| `HTTP_TOKEN` | No | The bearer token for `--http`. It replaces `--http-token` and keeps the token out of the process list. |
| `JELLYFIN_USER_ID` | No | The user that user-scoped calls act as, by user ID or username. Without it, a user token acts as its own user, and an API key acts as the first administrator. |
| `TZ` | No | The time zone, such as `America/New_York`, in which the server states today's date, reads dates such as `2024-01-31` in tool inputs, and gives the dates and times in tool results. It defaults to the system time zone, which is UTC in the Docker image. A name the system doesn't know falls back to UTC with a warning at startup. Windows ignores `TZ` and always uses the system time zone. |

### Toolsets

The 25 tools form eight `<verb>-<noun>` groups (~8,450 context tokens in total, including ~650 tokens of server instructions). Groups starting with `find-` or `monitor-` are strictly read-only; the rest include writes. Legacy group names (`discovery`, `media`, `user`, `playback`, `content`, `analytics`, `admin`, `manage-server`, `livetv`) still work as aliases.

| Toolset | Mode | Tools | Tokens | Covers |
|---------|------|-------|--------|--------|
| `find-media` | Read-only | 14 | ~3,000 | Search, browse, item details, recommendations, TV and music, catalog reports, and read-only views of playlists, metadata, subtitles, and images |
| `monitor-media` | Read-only | 2 | ~550 | Watch history, household play stats, and active sessions |
| `monitor-server` | Read-only | 7 | ~1,400 | System health, storage, logs, activity, sessions, and read-only views of settings, tasks, backups, users, devices, plugins, and folders |
| `my-media` | Read + Write | 2 | ~650 | Favorites, ratings, played state, and playlists |
| `control-playback` | Read + Write | 2 | ~520 | Active sessions, starting playback, and remote playback control |
| `manage-media` | Read + Write | 5 | ~1,800 | Collections, metadata, video versions, subtitles, images, and library scans or refreshes |
| `admin-server` | Read + Write | 6 | ~2,250 | System info, users, library folders and item deletion, plugins, devices, API keys, tasks, backups, server settings, and power |
| `live-tv` | Read + Write | 1 | ~300 | Channels, guide, tuners, recordings, and DVR timers |

Combine only the groups each role needs, such as `--toolsets find-media,control-playback` (~4,150 tokens with instructions) to browse and play. Over `--http`, append `?toolsets=...` and `?read_only=true` to `/mcp` to narrow a connection on the fly (query parameters can only narrow, never widen, the server's startup flags, and invalid query values return `400`). See [tools](internal/server/tools) for every tool with its description.

### Access Control Examples

```sh
# Read-only discovery and catalog reports
jellyfin-mcp --toolsets find-media

# Shared household setup: browse, play, and manage favorites and playlists
jellyfin-mcp --toolsets find-media,my-media,control-playback

# Library curation without server or user administration
jellyfin-mcp --toolsets find-media,manage-media

# Read-only server health and watch-history monitoring
jellyfin-mcp --toolsets monitor-server,monitor-media

# Full access, refusing deletes, replacements, and restarts
jellyfin-mcp --disable-destructive
```

## MCP Capabilities

Beyond tools, jellyfin-mcp implements the MCP features below for clients that support them.

**Resources**: Thirteen live data endpoints the assistant reads without a tool call, including server info, the library list, active sessions, now playing, favorites, and recently played. See [resources](internal/server/resources) for the full list.

**Resource subscriptions**: A client can subscribe to the session and content resources and receive a notification when they change. The server polls sessions every 10 seconds and content, such as latest additions and recently played, every 60 seconds, and it polls a group only while a client subscribes to one of its resources. A client's subscriptions end with its session. Over stdio, and on MCP 2026-07-28 when its subscription stream closes, that is when the client disconnects. An HTTP client on an older protocol keeps its session until it closes the session or 30 minutes pass without a request, so a client that only listens for updates must send a request, such as a ping, at least every 30 minutes to stay subscribed.

**Prompts**: Nineteen workflows the assistant invokes for multi-step tasks. See [prompts](internal/server/prompts) for the full list.

**Completions**: Prompt arguments and resource template URIs complete as you type. Fixed vocabularies such as genres and language codes complete from a list, and library names, usernames, and item, user, and library IDs complete from the server.

**Logging**: The server writes each tool call and its duration to stderr for local debugging. It sends no MCP log notifications, which the current protocol deprecates, and doesn't advertise the logging capability.

## Caveats

**API key permissions**: The API key carries every permission Jellyfin gives an API key. On a shared or less trusted server, pair it with `--read-only` or `--toolsets` to limit what the assistant can do. jellyfin-mcp sends the key in the `Authorization` header, which every supported Jellyfin version accepts, so no server setting needs to change.

**Network exposure**: Over stdio, only the local MCP client process reaches the server. Over HTTP, pass `--http-token` whenever the server is reachable beyond localhost. The server refuses to start on an address other than localhost without a token.

**Jellyfin version**: jellyfin-mcp supports Jellyfin 10.11 and 12.x, and logs a warning at startup when the server is older. A few features need Jellyfin 12: filtering by audio or subtitle language, filtering series by resolution, showing an item's original language, and showing which collections an item belongs to. Activity log filters work on both: Jellyfin 12 filters on the server, and on 10.11 jellyfin-mcp scans the 2,000 newest entries.

**Single binary**: jellyfin-mcp is a statically compiled Go binary with no runtime dependencies. It needs no Node.js, Python, Java, or container runtime. The npm package is a delivery wrapper around the same binary.

## License

[MIT](LICENSE)

## AI Disclosure

AI tools helped write this project. Hard work went into SDK compliance, usability, and keeping the output helpful, accurate, and lean.
