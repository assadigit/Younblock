# HANDOFF — current state and next steps

> Agents: read AGENTS.md in the repo root first, and follow it for the
> whole session.

## Session goal (the internet preflight round — D124, released)

Make a false Connected impossible when the device has no working
internet: a connect run verifies actual internet reachability before
anything else (listener, proxy, VPN session), a failed check shows the
honest "No internet connection" warning with the existing Retry
action, and the fix works identically on Windows, Linux and Android.
**Delivered AND released: v0.8.12** (app 1.6.19, versionCode 49,
release id 470562137) — all 16 assets built from the tagged tree,
uploaded, and byte-verified 16/16 through the API (octet-stream
re-download + sha256). The v0.8.11 release page carries the
superseding pointer.

## Current state

- `internal/engine/preflight.go` — the preflight: native report
  (engine.ConnectivityReporter) → active-interface fast-fail → hedged
  HTTPS probe (config.InternetProbe*). Wired into connectSequence
  BEFORE the start gate (health.go), outside the start budget.
- `internal/platform/android` — ConnectivityFunc door; `mobile` — the
  bound mobile.ConnectivityProbe ("ok"/"none"/"unknown", whitelisted)
  and NewEngine's 4th parameter; Kotlin's NativeConnectivity
  (ConnectivityManager, VALIDATED, VPN transports skipped) +
  preflight-gated stateListener/reconcile in MainActivity.
- `internal/platform/stub` — settable reporter; test constructor
  fast-passes (hermetic suites), production stub.New() reports unknown.
- Copy: frontend/src/lib/backend.ts (NO_INTERNET_ERROR),
  engine_adapter.go + ui_bridge.go (MessageSource),
  cmd/younblock-lite/view.go (failedSubLine).
- CHANGELOG (Unreleased, D124), DECISIONS D124, PROGRESS (the
  v0.8.12 round record with the full release table).

## Verified (across the two sessions of this round)

- `go vet ./...` and `go test ./...` — all 20 packages green.
- Cross-compiles: windows/amd64+386 (the app and the lite exe),
  linux/amd64+386, android/arm64.
- The three build lanes ran to completion in the sandbox: build.sh
  (11 desktop artifacts, native webkit lane included),
  build-lite-desktop.sh (2 exes), build-android.sh (gomobile bind +
  Gradle BUILD SUCCESSFUL — the APK shipped in the release), and
  build-offline-pack.sh (the 192M pack from the tag's git archive).
- Live production-path checks: working internet → phase on in 0.8 s
  (the probe adds ~0.5 s); no-route endpoints → phase error
  NO_INTERNET in 5.5 s (4 s timeout + hedge) — never a hang, never a
  false Connected.
- The release: 16/16 assets byte-identical on API re-download
  (sha256); tag v0.8.12 = release-bump commit e455c66, pushed to
  origin with the tag.

## Not verified here (needs the owner's machines)

- On-device behavior of the ConnectivityManager verdicts (airplane
  mode, Wi-Fi without internet, healthy Wi-Fi; no VPN session on a
  failed preflight) — install the v1.6.19.apk from the release and
  try the three shapes.
- The offline warning in the Windows Wails shell and the lite exe on
  a real Windows (disconnect the network, press Connect).
- The Windows-side installer scripts (build.bat /
  build-lite-desktop.bat) were not run on a Windows machine — the
  cross-built exes in the release are the shipping ones.

## Next steps

1. Owner's field check: install v1.6.19.apk, verify the three Android
   shapes and that no VPN session appears on a failed preflight.
2. Owner's field check: Windows offline press in both shells.
3. Next round: whatever the owner's report brings; the preflight
   round is closed.
