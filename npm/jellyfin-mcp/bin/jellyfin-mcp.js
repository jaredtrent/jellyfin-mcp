#!/usr/bin/env node
"use strict";

const { spawn } = require("node:child_process");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");

const PLATFORMS = {
  "darwin-arm64": { pkg: "@jaredtrent/jellyfin-mcp-darwin-arm64", bin: "jellyfin-mcp" },
  "darwin-x64": { pkg: "@jaredtrent/jellyfin-mcp-darwin-x64", bin: "jellyfin-mcp" },
  "linux-arm64": { pkg: "@jaredtrent/jellyfin-mcp-linux-arm64", bin: "jellyfin-mcp" },
  "linux-x64": { pkg: "@jaredtrent/jellyfin-mcp-linux-x64", bin: "jellyfin-mcp" },
  "win32-arm64": { pkg: "@jaredtrent/jellyfin-mcp-win32-arm64", bin: "jellyfin-mcp.exe" },
  "win32-x64": { pkg: "@jaredtrent/jellyfin-mcp-win32-x64", bin: "jellyfin-mcp.exe" },
};

function resolveBinary() {
  const key = `${process.platform}-${process.arch}`;
  const candidates = [key];
  // Allow x64 emulation fallback on arm64 macOS/Windows if only x64 was installed.
  if (key === "win32-arm64") candidates.push("win32-x64");
  if (key === "darwin-arm64") candidates.push("darwin-x64");

  for (const candidate of candidates) {
    const target = PLATFORMS[candidate];
    if (!target) continue;

    try {
      return require.resolve(`${target.pkg}/bin/${target.bin}`);
    } catch (_) {
      // Fallback for local repository testing (`make npm-build` inside a git checkout).
      const repoRootMarker = path.resolve(__dirname, "..", "..", "VERSION");
      if (fs.existsSync(repoRootMarker)) {
        const localPath = path.resolve(__dirname, "..", "..", "packages", candidate, "bin", target.bin);
        if (fs.existsSync(localPath)) {
          return localPath;
        }
      }
    }
  }

  const target = PLATFORMS[key];
  if (!target) {
    process.stderr.write(
      `jellyfin-mcp: unsupported platform ${key}. Download a binary or build from source at https://github.com/jaredtrent/jellyfin-mcp\n`
    );
  } else {
    process.stderr.write(
      `jellyfin-mcp: platform package ${target.pkg} is not installed (check that optionalDependencies were not disabled with --omit=optional or --no-optional).\n`
    );
  }
  process.exit(1);
}

const binPath = resolveBinary();

if (process.platform !== "win32") {
  try {
    fs.accessSync(binPath, fs.constants.X_OK);
  } catch (_) {
    try {
      fs.chmodSync(binPath, 0o755);
    } catch (_) {
      // Ignore read-only filesystem errors; spawn will report any remaining permission failure.
    }
  }
}

const child = spawn(binPath, process.argv.slice(2), {
  stdio: "inherit",
});

for (const sig of ["SIGINT", "SIGTERM", "SIGHUP"]) {
  process.on(sig, () => {
    if (!child.killed) {
      child.kill(sig);
    }
  });
}

child.on("error", (err) => {
  process.stderr.write(`jellyfin-mcp: failed to start ${binPath}: ${err.message}\n`);
  process.exit(1);
});

child.on("exit", (code, signal) => {
  if (signal) {
    const sigNum = os.constants.signals[signal];
    process.exit(sigNum ? 128 + sigNum : 1);
  }
  process.exit(code ?? 1);
});
