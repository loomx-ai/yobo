# Contributing to Yobo

Use GitHub Issues for reproducible bugs and feature requests. Check [priorities](ROADMAP.md) before starting a large change. Please follow the [code of conduct](CODE_OF_CONDUCT.md) and report sensitive issues [privately](SECURITY.md).

## Work locally

1. Follow [Get started](GETTING_STARTED.md). Run `make dev` for renderer hot reload. Restart when changing Go, Electron main or preload code.
2. Keep the change small. Add a regression test near the behavior it exercises. Use synthetic data and English source text. Keep translations and non-English fixtures in resource files.
3. On macOS or Linux, use `make test` for static checks, generated contracts, Go race tests and frontend tests. Use `make verify` in a graphical session for the production build, Electron suite and restart check. Linux desktop tests need an unlocked Secret Service keyring and a window manager. On Windows, run `npm --prefix apps test`, `npm --prefix apps run build:desktop`, `npm --prefix apps run test:smoke` and `npm --prefix apps run test:desktop`. The Windows suite skips `lan-device-group` and `routines` because their fixtures require `/bin/sh` and `python3`. The Windows job in `.github/workflows/unit-tests.yml` also exercises native process, shell, storage and runtime behavior. Desktop tests may use the clipboard. Live integration tests are opt-in and can use real credentials, network calls and paid usage.
4. Describe the user-visible result and the commands you ran in the pull request. Redact account details and private paths from screenshots. Only contribute material you have permission to distribute under the applicable license.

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
