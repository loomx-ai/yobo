.PHONY: help install check-ready build dev start contracts check test test-integration test-desktop verify package preview release-mac
install:
	npm --prefix apps ci --include=dev
	npm --prefix apps exec --no -- install-electron
	cd server && go mod download
check-ready:
	node apps/scripts/check-ready.mjs
build: check-ready
	npm --prefix apps run build:desktop
start: build
	node apps/scripts/check-ready.mjs --desktop
	npm --prefix apps run desktop
dev: build
	node apps/scripts/check-ready.mjs --desktop
	node apps/scripts/dev.mjs
contracts:
	cd server && go run ./scripts --root ..
	node apps/scripts/agent-catalog.mjs
check: check-ready
	node apps/scripts/check-source-language.mjs
	node apps/scripts/check-architecture.mjs
	server/scripts/check-contracts.sh
	node apps/scripts/agent-catalog.mjs --check
	cd server && go vet ./...
test: check
	cd server && go test -race -count=1 ./...
	npm --prefix apps test
test-integration: TEST_RUN ?= ^(TestRealHarness|TestRealAntigravityChat|TestRealWorkflow|TestRealSyncHarnessSwitchAndRewind|TestRealCodexWorkerResultResumesChat|TestRealQoderInstall|TestLinkPreviewLive)$$
test-integration:
	@case "$$YOBO_TEST_ENGINE" in ''|codex|deepseek|qoder|antigravity|opencode) ;; *) echo 'YOBO_TEST_ENGINE must be codex, deepseek, qoder, antigravity, or opencode.' >&2; exit 2;; esac; \
	if [ -z "$$YOBO_TEST_ENGINE" ] && [ "$$YOBO_TEST_WORKFLOW" != 1 ] && [ "$$YOBO_TEST_SYNC_HARNESS" != 1 ] && [ "$$YOBO_TEST_INSTALL_QODER" != 1 ] && [ "$$YOBO_TEST_LINK_PREVIEW_NETWORK" != 1 ]; then \
		echo 'Select YOBO_TEST_ENGINE, YOBO_TEST_WORKFLOW=1, YOBO_TEST_SYNC_HARNESS=1, YOBO_TEST_INSTALL_QODER=1, or YOBO_TEST_LINK_PREVIEW_NETWORK=1.' >&2; exit 2; \
	fi
	cd server && go test -tags integration ./internal/engine ./internal/linkpreview ./internal/app/... -run '$(TEST_RUN)' -count=1 -v -timeout 15m
test-desktop: build
	npm --prefix apps run test:desktop
verify: test test-desktop
	npm --prefix apps run test:smoke
package: build
	node apps/scripts/check-ready.mjs --desktop
	npm --prefix apps run package
preview: build
	node apps/scripts/package-mac.mjs preview
release-mac: build
	node apps/scripts/package-mac.mjs release
help:
	@case "$${LC_ALL:-$${LC_MESSAGES:-$$LANG}}" in \
		zh_TW*|zh_HK*|zh_MO*|zh-Hant*|zh-TW*|zh-HK*|zh-MO*) locale=zh-TW;; \
		zh*) locale=zh-CN;; \
		*) locale=en;; \
	esac; \
	cat "apps/shared/locales/cli-help.$$locale.txt"
