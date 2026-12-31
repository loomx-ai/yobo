# Desktop builds

Build on the target operating system. From the repository root, run `npm --prefix apps ci --include=dev` and `npm --prefix apps exec --no -- install-electron`. Run `npm --prefix apps run build:desktop`, `npm --prefix apps test` and `npm --prefix apps run test:smoke` to verify a native launch and restart with an isolated profile.

`npm --prefix apps run package` packages the current build as a directory under `release/`. To rebuild and create a local Linux AppImage or Windows NSIS installer, run `npm --prefix apps run dist` on that platform. These commands disable publishing. Keep the whole unpacked directory together, including `resources/yobo-server` on Linux or `resources/yobo-server.exe` on Windows. The installers need separate signing and distribution checks before public release.

## Cut a release

Open **Actions → Cut release → Run workflow**. Tag pushes do not start a release. Keep the default `dry_run` selected to rehearse on a branch with read-only repository permissions. To create a release, select `main` and clear `dry_run`.

Choose `rc` for the next patch candidate or to increment an existing candidate. Choose `patch` to promote the latest candidate or increment the stable patch. `minor` and `major` start new stable versions. Use `X.Y.Z-rc.N` for candidates and `X.Y.Z` for stable releases, without `v`.

For publication, an explicit `version` must exceed the manifest and existing release tags. For the first stable release only, if there are no version tags, choose `patch` and enter the exact stable version already in the manifest. This preserves the source tree and records the run ID in a separate release commit. A read-only `patch` rehearsal can repeat that version while it remains the only release tag.

Both modes use the same checks. Preparation records the source commit, version and Git tree after updating the manifest and lockfile. Each test and installer job applies that version and verifies the tree before installing dependencies. The three installer builds start after **Desktop checks passed**. Verification requires exactly one installer and matching SHA-256 file per platform. A rehearsal stops here.

The macOS job signs two isolated Electron test apps with a temporary identity. The update includes the real dependency notices. It uses the release's updater against a simulated GitHub response, retries an incomplete download, waits for active work and verifies the native installer relaunches the second version. The test keychain is removed on exit. Production signing stays local.

Only the final publication job can write to the repository. It checks the tested tree again, creates a version commit from the selected revision, tags it `v<version>` without moving `main`, and opens a draft.

- Candidates publish as GitHub prereleases after the downloaded files match the verified set and all six uploaded file digests match GitHub's records. macOS uses ad hoc signing without notarization. Windows and Linux previews are unsigned.
- Stable releases stay in draft. Check out the tag, complete the signing and distribution checks below, upload verified production assets and checksums, then publish the draft. Keep preview installers out of stable releases.

If a job fails after preparation, use **Re-run failed jobs** on the original run to retain its version and source. An existing tag must match the run ID, parent commit and tested tree. Recovery can resume a matching draft and upload missing files. A newer release tag blocks publication of a superseded version. Stop and investigate a conflicting tag, a published release or mismatched assets. Never move a release tag or overwrite uploaded files.

Download the macOS arm64 DMG, Windows x64 NSIS installer or Linux x64 AppImage from the run's artifacts within 14 days. Extract the artifact and verify its checksum with `shasum -a 256 -c *.sha256` on macOS, `sha256sum -c *.sha256` on Linux, or compare `Get-FileHash *.exe` with the checksum file on Windows. Run `chmod +x *.AppImage` before launching on Linux.

## macOS builds

### Usage statistics release checks

Only the official macOS release path injects a project token into the packaged service. Supply `YOBO_POSTHOG_PROJECT_TOKEN` locally from the dedicated US production project's capture settings. The public ingestion token is extractable from the app. Never substitute a personal API key or put any token in Git, build logs, shell history or issue reports. Ordinary builds and previews stay disabled even when the variable is present.

1. Run `node apps/scripts/check-telemetry.mjs` for isolated builds with a dummy token and a loopback-only proxy. After the desktop build, also run `node apps/scripts/check-telemetry.mjs --ui` to verify startup without a notice, payload preview and opt-out in Electron. Run `cd server && go test -race ./...` and the desktop checks above.
2. Use separate production and validation projects. Use synthetic data only in validation. Verify UTC, discarded IPs, paused GeoIP, access and private dashboards. Confirm the production project's three-month retention still matches the in-app disclosure and `PRIVACY.md`. Check billing alerts and rehearse deletion handling in validation.
3. In validation, compare the preview with ingested UUIDs, verify the profile flag and absence of IP and location fields, and check dashboard revisions and cohort windows. Verify an upgrade, explicit opt-out, DNT, sleep, reconnect, stale hosts and offline retry on the intended distribution build. Record mainland connectivity separately from successful ingestion.
4. Confirm the signed app contains the matching stable desktop and service versions, and that ordinary output directories contain only disabled builds. The packaging script checks token syntax only. Verify project ownership and region independently. Stop distribution if production isolation or privacy checks are incomplete.

### Packaging

Use the public source distribution on an Apple silicon Mac. Run `make install` and `make verify` first. No command here publishes a release.

- `make package` builds a local app directory.
- `make preview` produces an ad hoc signed DMG and SHA-256 file under `release/` for local testing. It has no Apple notarization or update feed.
- Before `make release-mac`, set `CSC_NAME` to the full Developer ID Application identity name or fingerprint from `security find-identity -v -p codesigning`, `YOBO_NOTARY_PROFILE` to a configured `notarytool` keychain profile and `YOBO_UPDATE_REPOSITORY` to the public GitHub `owner/repository`. This command sends the app and DMG to Apple for notarization. It validates the tickets before copying the DMG, update ZIP and checksums to `release/`.

Before distributing an official stable build, verify the bundle ID and signing team, check the licenses and connector material, test an upgrade on a separate Mac, and verify the hashes with `shasum -a 256 -c` from the output directory. Keep signing credentials out of Git and pull request workflows.

Official macOS builds check the latest public GitHub release at startup and daily. Match the `v` tag to the version in `apps/package.json` and attach the signed `Yobo-<version>-mac-arm64.zip` alongside the DMG. Verify the release asset has an uploaded state, positive size and SHA-256 digest. The desktop compares the downloaded ZIP with that size and digest before handing the local archive to Electron for signature verification and installation.

Extract the final update ZIP with `ditto -x -k` into an empty directory. Inside it, `find Yobo.app -type f ! -perm -200` must print nothing. ShipIt updates metadata on every file during installation. Read-only copies of notices from the Go module cache can prevent the update even when the app passes signature and notarization checks.

Test two signed versions on a separate Mac before distribution. Confirm **Later** leaves the archive untouched. Choose **Download update** and check the sidebar progress, retry after a network interruption, automatic restart after active work completes, and the installed version. Forks should use a different bundle ID, signing identity and release repository.
