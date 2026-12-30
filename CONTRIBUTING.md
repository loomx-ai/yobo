# Contributing to Yobo

Use GitHub Issues for reproducible bugs and feature requests. Check [priorities](ROADMAP.md) before starting a large change. Please follow the [code of conduct](CODE_OF_CONDUCT.md) and report sensitive issues [privately](SECURITY.md).

## Work locally

1. Follow [Get started](GETTING_STARTED.md). Run `make dev` for renderer hot reload. Restart when changing Go, Electron main or preload code.
2. Keep the change small. Add a regression test near the behavior it exercises. Use synthetic data and English source text. Keep translations and non-English fixtures in resource files.
3. On macOS or Linux, run `make check` for the source language, architecture, generated contracts and `go vet`. Run `make test` to include Go race tests and frontend tests. Use `make verify` in a graphical session for the production build, Electron suite and restart check. Linux desktop tests need an unlocked Secret Service keyring and a window manager. On Windows, run `npm --prefix apps test`, `npm --prefix apps run build:desktop`, `npm --prefix apps run test:smoke` and `npm --prefix apps run test:desktop`. The Windows suite skips `lan-device-group` and `routines` because their fixtures require `/bin/sh` and `python3`. Desktop tests may use the clipboard. Live integration tests are opt-in and can use real credentials, network calls and paid usage.
4. Describe the user-visible result and the commands you ran in the pull request. Redact account details and private paths from screenshots. Only contribute material you have permission to distribute under the applicable license.

## Continuous integration

[Desktop tests](.github/workflows/unit-tests.yml) runs on pull requests, merge groups and pushes to `main`. Use **Actions → Desktop tests → Run workflow** to check a branch before opening a pull request. A new revision supersedes the previous run for the same pull request or `main` push. Merge groups, manual checks and release rehearsals run independently.

The first job runs `make check`, offline release recovery tests, frontend type checks and unit tests. Then Linux and macOS run Go race tests, and Windows compiles the Go suite and exercises native integration tests. All three platforms build the app, test startup and restart, run the Electron suite and check the unpacked app's resources.

macOS also installs a signed test update and verifies that the new app launches. To reproduce it on Apple silicon, install the desktop dependencies and Homebrew OpenSSL 3, then run `bash .github/scripts/test-mac-upgrade.sh`. The test creates a temporary signing identity and removes its keychain on exit.

Use **Desktop checks passed** as the required status check. It requires both the first job and the full platform matrix to succeed. Inspect the individual jobs for failure details.

For a current same-repository pull request or `main` push, [runner recovery](.github/workflows/recover-desktop-runner.yml) can requeue an unassigned macOS job once. It requires a GitHub capacity error, no runner, no executed steps and no other failed test job. It reads GitHub metadata without checking out code. Test failures, cancelled workflows and release runs need manual review.

## Commit messages

Use `type(scope): short English summary` for commit subjects and pull request titles. Choose a lowercase type and scope, start the summary with an imperative verb and omit the final period.

- `feat(telemetry): add an opt-out for usage statistics`
- `fix(desktop): restore the chat scroll position`
- `ci(release): run desktop tests before packaging`

## Where to start

| Change | First steps |
| --- | --- |
| Agent | Register it in `server/internal/engine/runtime.go` and `apps/desktop/src/agents.ts`. Test detection, approval, cancellation and missing executables with a fake process. |
| Channel | Start with `server/internal/app/dingtalkchannel`. Exercise sender restrictions and duplicate delivery with synthetic messages. |
| Connector | Use the [catalog tools](CATALOG.md) and add tests for authorization, preview and failure recovery. A listing alone does not enable a hosted action. |
| Routine | Add the trigger in `server/internal/routines` and the control in `apps/desktop/src/features/routines`. Test time zones and restart behavior. |
| Translation | Update matching keys in `apps/shared/locales/zh-CN.json` and `zh-TW.json`. For a new locale, register it in the language selector, renderer and native shell. Test missing-key fallback. |

After changing public Go types, run `make contracts` and include the generated changes. See [packaging](RELEASING.md) for local builds.
