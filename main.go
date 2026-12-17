package main

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/jaredtrent/jellyfin-mcp/internal/server"
)

func main() {
	var cfg server.Config

	rootCmd := &cobra.Command{
		Use:   "jellyfin-mcp",
		Short: "Jellyfin MCP Server",
		Long:  "Model Context Protocol server for Jellyfin media server integration.",
		Run: func(_ *cobra.Command, _ []string) {
			server.Run(cfg)
		},
	}

	flags := rootCmd.Flags()
	flags.StringVar(&cfg.Toolsets, "toolsets", "", "comma-separated toolset groups to enable (default: all)")
	flags.BoolVar(&cfg.ReadOnly, "read-only", false, "expose only read-only tools and read-only actions of mixed tools (pure write tools and write actions are omitted)")
	flags.BoolVar(&cfg.DisableDestructive, "disable-destructive", false, "refuse destructive actions (deletes, removals, metadata or image replacements, restores, plugin disables and uninstalls, restarts, shutdowns, API key creation and revocations, cancellations, version merges and splits, Quick Connect authorizations, and password, policy, trigger, and configuration changes) while allowing other writes")
	flags.BoolVar(&cfg.HTTPMode, "http", false, "run as HTTP server instead of stdio")
	flags.StringVar(&cfg.HTTPAddr, "addr", "127.0.0.1:8080", "HTTP listen address (only used with --http)")
	flags.StringVar(&cfg.HTTPToken, "http-token", os.Getenv("HTTP_TOKEN"), "bearer token for HTTP authentication (only used with --http; defaults to the HTTP_TOKEN environment variable, which keeps the token out of the process list)")

	rootCmd.SetUsageTemplate(usageTemplate())

	if err := rootCmd.Execute(); err != nil {
		os.Exit(1)
	}
}

func usageTemplate() string {
	var sb strings.Builder

	sb.WriteString(`Usage:{{if .Runnable}}
  {{.UseLine}}{{end}}

Environment variables:
  JELLYFIN_URL        Server URL (default: https://jellyfin_host:8920)
  JELLYFIN_API_KEY    API key (required)
  JELLYFIN_USER_ID    User ID or username (optional; defaults to the first administrator)
  HTTP_TOKEN          Bearer token for --http (or pass --http-token)
  TZ                  Time zone for today's date and for dates in tool inputs and results

Flags:
{{.LocalFlags.FlagUsages | trimTrailingWhitespaces}}

Toolsets:
`)

	tsMap := server.ToolsetNames()
	names := make([]string, 0, len(tsMap))
	for name := range tsMap {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		fmt.Fprintf(&sb, "  %-18s %s\n", name, strings.Join(tsMap[name], ", "))
	}

	sb.WriteString(`
Examples:
  jellyfin-mcp                                          # stdio (default)
  jellyfin-mcp --http                                   # HTTP on 127.0.0.1:8080
  jellyfin-mcp --http --http-token secret               # HTTP with auth
  jellyfin-mcp --http --addr 127.0.0.1:9090             # HTTP on custom port
  jellyfin-mcp --http --toolsets find-media             # HTTP, read-only discovery tools
  jellyfin-mcp --http --read-only                       # HTTP, read-only tools and actions
`)

	return sb.String()
}
