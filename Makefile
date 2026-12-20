VERSION := $(shell cat npm/VERSION | tr -d '[:space:]')
BINARY := jellyfin-mcp
NPM_DIR := npm
GO_SRC := $(shell find internal -name '*.go') main.go go.mod go.sum

GO_BUILD_FLAGS := -trimpath -ldflags="-s -w -X github.com/jaredtrent/jellyfin-mcp/internal/server.version=$(VERSION)"

.PHONY: build npm-build build-local dist test vet lint check list-binaries version-sync \
        mcp-validate npm-publish clean version-bump

# Release archives as os/arch/name. The names carry no version, so the link
# https://github.com/jaredtrent/jellyfin-mcp/releases/latest/download/<archive>
# that the README's install commands use always reaches the newest release. The
# archives carry no macOS file attributes, which tar on Linux warns about.
DIST_TARGETS := linux/amd64/linux_x64 linux/arm64/linux_arm64 darwin/arm64/macOS_apple-silicon \
        darwin/amd64/macOS_intel windows/amd64/windows_x64 windows/arm64/windows_arm64

# Cross-platform npm binary subpackages as goos/goarch/pkg_dir/bin_name.
NPM_TARGETS := darwin/arm64/darwin-arm64/jellyfin-mcp \
        darwin/amd64/darwin-x64/jellyfin-mcp \
        linux/arm64/linux-arm64/jellyfin-mcp \
        linux/amd64/linux-x64/jellyfin-mcp \
        windows/arm64/win32-arm64/jellyfin-mcp.exe \
        windows/amd64/win32-x64/jellyfin-mcp.exe

## build: Alias for npm-build (cross-platform binaries for npm packages)
build: npm-build

## npm-build: Compile Go binaries and stage LICENSE for all cross-platform npm packages
npm-build: $(GO_SRC) LICENSE
	cp LICENSE $(NPM_DIR)/jellyfin-mcp/LICENSE
	@for t in $(NPM_TARGETS); do \
		os=$${t%%/*}; rest=$${t#*/}; arch=$${rest%%/*}; rest2=$${rest#*/}; pkg=$${rest2%%/*}; bin=$${rest2#*/}; \
		out="$(NPM_DIR)/packages/$$pkg/bin/$$bin"; \
		echo "Building npm package binary $$pkg ($$os/$$arch)"; \
		mkdir -p "$$(dirname "$$out")"; \
		cp LICENSE "$(NPM_DIR)/packages/$$pkg/LICENSE"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build $(GO_BUILD_FLAGS) -o "$$out" . || exit 1; \
		if [ "$$os" != "windows" ]; then chmod 0755 "$$out"; fi; \
	done

## build-local: Compile Go binary for native platform (dev testing)
build-local:
	mkdir -p build
	go build $(GO_BUILD_FLAGS) -o build/$(BINARY) .

## dist: Build the release archives for every platform into dist/, with checksums.txt
dist:
	rm -rf dist && mkdir -p dist
	cp LICENSE dist/LICENSE
	@for t in $(DIST_TARGETS); do \
		os=$${t%%/*}; rest=$${t#*/}; arch=$${rest%%/*}; name=$${rest#*/}; \
		echo "Building $(BINARY)_$$name"; \
		if [ "$$os" = windows ]; then \
			CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build $(GO_BUILD_FLAGS) -o dist/$(BINARY).exe . && \
			(cd dist && zip -q -X $(BINARY)_$$name.zip $(BINARY).exe LICENSE && rm $(BINARY).exe) || exit 1; \
		else \
			CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build $(GO_BUILD_FLAGS) -o dist/$(BINARY) . && \
			COPYFILE_DISABLE=1 tar --no-xattrs -czf dist/$(BINARY)_$$name.tar.gz -C dist $(BINARY) LICENSE && rm dist/$(BINARY) || exit 1; \
		fi; \
	done
	rm -f dist/LICENSE
	cd dist && shasum -a 256 $(BINARY)_* > checksums.txt
	@echo "Built version $(VERSION):" && cat dist/checksums.txt

## test: Run all tests
test:
	go test ./...

## vet: Static analysis
vet:
	go vet ./...

## lint: Run golangci-lint
lint:
	golangci-lint run ./...

## check: Run vet, lint, and tests together
check: vet lint test

## list-binaries: Show built binaries
list-binaries:
	@echo "NPM platform binaries:"
	@ls -lh $(NPM_DIR)/packages/*/bin/* 2>/dev/null || echo "  (not built; run 'make npm-build')"
	@echo "Local binary:"
	@ls -lh build/$(BINARY) 2>/dev/null || echo "  (not built; run 'make build-local')"

## version-sync: Update npm package.json files and server.json to match npm/VERSION
version-sync:
	@echo "Syncing version $(VERSION)..."
	@jq --arg v "$(VERSION)" '.version = $$v | .optionalDependencies |= with_entries(.value = $$v)' \
		$(NPM_DIR)/jellyfin-mcp/package.json > $(NPM_DIR)/jellyfin-mcp/package.json.tmp && \
		mv $(NPM_DIR)/jellyfin-mcp/package.json.tmp $(NPM_DIR)/jellyfin-mcp/package.json
	@for pkg_json in $(NPM_DIR)/packages/*/package.json; do \
		jq --arg v "$(VERSION)" '.version = $$v' "$$pkg_json" > "$$pkg_json.tmp" && \
			mv "$$pkg_json.tmp" "$$pkg_json" || exit 1; \
	done
	@jq --arg v "$(VERSION)" ' \
		.version = $$v | \
		.packages |= map( \
			if .registryType == "npm" then .version = $$v \
			elif .registryType == "oci" then .identifier = ("ghcr.io/jaredtrent/jellyfin-mcp:" + $$v) \
			else . end \
		)' server.json > server.json.tmp && mv server.json.tmp server.json
	@echo "Done. All packages and server.json synced to $(VERSION)."

## mcp-validate: Verify version alignment across npm/VERSION, package.json files, and server.json
mcp-validate:
	@echo "Validating MCP Registry manifest and package alignment for $(VERSION)..."
	@test "$$(jq -r '.version' $(NPM_DIR)/jellyfin-mcp/package.json)" = "$(VERSION)" || \
		(echo "Error: npm/jellyfin-mcp/package.json version mismatch" >&2; exit 1)
	@jq -e --arg v "$(VERSION)" '.optionalDependencies | to_entries | all(.value == $$v)' \
		$(NPM_DIR)/jellyfin-mcp/package.json >/dev/null || \
		(echo "Error: npm/jellyfin-mcp/package.json optionalDependencies version mismatch" >&2; exit 1)
	@for pkg_json in $(NPM_DIR)/packages/*/package.json; do \
		test "$$(jq -r '.version' "$$pkg_json")" = "$(VERSION)" || \
			(echo "Error: $$pkg_json version mismatch" >&2; exit 1); \
	done
	@test "$$(jq -r '.version' server.json)" = "$(VERSION)" || \
		(echo "Error: server.json version mismatch" >&2; exit 1)
	@test "$$(jq -r '.name' server.json)" = "$$(jq -r '.mcpName' $(NPM_DIR)/jellyfin-mcp/package.json)" || \
		(echo "Error: server.json name does not match package.json mcpName" >&2; exit 1)
	@test "$$(jq -r '.packages[] | select(.registryType=="npm") | .version' server.json)" = "$(VERSION)" || \
		(echo "Error: server.json npm package version mismatch" >&2; exit 1)
	@test "$$(jq -r '.packages[] | select(.registryType=="oci") | .identifier' server.json)" = "ghcr.io/jaredtrent/jellyfin-mcp:$(VERSION)" || \
		(echo "Error: server.json oci package identifier mismatch" >&2; exit 1)
	@test "$$(jq -r '.description | length' server.json)" -le 100 || \
		(echo "Error: server.json description exceeds 100 characters" >&2; exit 1)
	@if command -v mcp-publisher >/dev/null 2>&1; then \
		mcp-publisher validate; \
	fi
	@echo "Alignment OK ($(VERSION))."

## npm-publish: Publish platform binary packages first, then root @jaredtrent/jellyfin-mcp
npm-publish:
	@test -f "$(NPM_DIR)/jellyfin-mcp/LICENSE" || \
		(echo "Error: missing $(NPM_DIR)/jellyfin-mcp/LICENSE (run 'make npm-build' first)" >&2; exit 1)
	@for t in $(NPM_TARGETS); do \
		rest=$${t#*/}; rest2=$${rest#*/}; pkg=$${rest2%%/*}; bin=$${rest2#*/}; \
		if [ ! -f "$(NPM_DIR)/packages/$$pkg/bin/$$bin" ] || [ ! -f "$(NPM_DIR)/packages/$$pkg/LICENSE" ]; then \
			echo "Error: missing binary or LICENSE in $(NPM_DIR)/packages/$$pkg (run 'make npm-build' first)" >&2; \
			exit 1; \
		fi; \
	done
	@extra_flags=""; \
	if [ "$${GITHUB_ACTIONS:-}" = "true" ]; then \
		if [ -n "$${NODE_AUTH_TOKEN:-}" ]; then \
			printf '//registry.npmjs.org/:_authToken=%s\n' "$$NODE_AUTH_TOKEN" > "$$HOME/.npmrc"; \
			echo "Authenticating to npm with NPM_TOKEN (--provenance)..."; \
		else \
			rm -f "$$HOME/.npmrc"; \
			echo "NPM_TOKEN not set; authenticating to npm with GitHub OIDC Trusted Publishing (--provenance)..."; \
		fi; \
		extra_flags="--provenance"; \
	else \
		if [ ! -f "$(NPM_DIR)/.npmrc" ]; then \
			echo "Error: npm/.npmrc not found. Copy npm/.npmrc.template to npm/.npmrc and add your token." >&2; \
			exit 1; \
		fi; \
		extra_flags="--userconfig=$$PWD/$(NPM_DIR)/.npmrc"; \
	fi; \
	for pkg_dir in $(NPM_DIR)/packages/* $(NPM_DIR)/jellyfin-mcp; do \
		pkg_name=$$(jq -r '.name' "$$pkg_dir/package.json"); \
		encoded_name=$$(printf '%s' "$$pkg_name" | sed 's|/|%2F|g'); \
		status=$$(curl -s -o /dev/null -w '%{http_code}' "https://registry.npmjs.org/$$encoded_name/$(VERSION)"); \
		if [ "$$status" = "200" ]; then \
			echo "Skipping $$pkg_name@$(VERSION) (already published on npm)."; \
			continue; \
		fi; \
		echo "Publishing $$pkg_name@$(VERSION)..."; \
		(cd "$$pkg_dir" && npm publish --access public $$extra_flags) || exit 1; \
	done
	@echo "All npm packages published for v$(VERSION)."

## clean: Remove built binaries, staged LICENSE copies, and release archives
clean:
	rm -rf $(NPM_DIR)/packages/*/bin $(NPM_DIR)/packages/*/LICENSE \
		$(NPM_DIR)/jellyfin-mcp/bin/jellyfin-mcp $(NPM_DIR)/jellyfin-mcp/LICENSE \
		build/$(BINARY) dist

## version-bump: Bump to today's date (CalVer YYYY.MMDD.#), incrementing build # if same day
version-bump:
	@current=$$(cat $(NPM_DIR)/VERSION | tr -d '[:space:]'); \
	today_year=$$(date +%Y); \
	today_mmdd=$$(date +%-m%d); \
	cur_year=$$(echo $$current | cut -d. -f1); \
	cur_mmdd=$$(echo $$current | cut -d. -f2); \
	cur_build=$$(echo $$current | cut -d. -f3); \
	if [ "$$today_year" = "$$cur_year" ] && [ "$$today_mmdd" = "$$cur_mmdd" ]; then \
		new="$$today_year.$$today_mmdd.$$((cur_build + 1))"; \
	else \
		new="$$today_year.$$today_mmdd.1"; \
	fi; \
	echo "$$new" > $(NPM_DIR)/VERSION; \
	echo "Version bumped: $$current -> $$new"
	@$(MAKE) version-sync
