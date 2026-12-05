# HANDOFF — current state and next steps

> Agents: read AGENTS.md in the repo root first, and follow it for the
> whole session.

## Session goal (the internet preflight round — D124)

Make a false Connected impossible when the device has no working
internet: a connect run verifies actual internet reachability before
anything else (listener, proxy, VPN session), a failed check shows the
honest "No internet connection" warning with the existing Retry
action, and the fix works identically on Windows, Linux and Android.
Delivered: engine preflight + typed NO_INTERNET code + state
preflight flag, Android ConnectivityManager door + preflight-gated VPN
service start + ACCESS_NETWORK_STATE, host copy on all three UI
surfaces, tests on every layer.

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
- CHANGELOG (Unreleased, D124), DECISIONS D124, this file.

## Verified this session

- `go build ./...` and `go vet` on Linux; GOOS=windows (full + lite),
  GOOS=linux (lite), GOOS=android/arm64 (mobile + internal) all build.
- `go test ./...` — every package green (webui and mobile included,
  with the frontend bundle built into internal/webui/dist).
- New suites: internal/engine/preflight_test.go (+ the internal pure
  test), mobile/preflight_test.go, the android adapter connectivity
  tests, the lite view NO_INTERNET case.
- Live production-path checks from this machine: working internet →
  phase on in 0.8 s (the probe adds ~0.5 s); no-route endpoints →
  phase error NO_INTERNET in 5.5 s (4 s timeout + hedge) — never a
  hang, never a false Connected.
- Kotlin: MainActivity.kt parses clean under kotlinc (all errors are
  missing-Android-SDK cascades; no syntax errors). frontend svelte-check
  and vite build: 0 errors.

## Not verified here (needs the owner's machines)

- The Android APK build (build-android.sh: gomobile bind + Gradle) —
  no Android SDK/NDK in this sandbox. The Go side is
  GOOS=android-verified; the Kotlin is syntax-verified only.
- The Windows installer build (build.bat / build-lite-desktop.bat) —
  GOOS=windows compiles; the packaging scripts were not run.
- On-device behavior of the ConnectivityManager verdicts (validated
  fast-pass, none fast-fail, captive-portal probe timeout) — the logic
  is unit-covered on the Go side; the field shapes are the Kotlin
  comments' to verify.

## Next steps

1. Run build-android.sh on a machine with the Android SDK; install the
   APK; verify the three Android shapes (airplane mode, Wi-Fi without
   internet, healthy Wi-Fi) and that no VPN session appears on a
   failed preflight.
2. Build the Windows edition and verify the offline warning in the
   Wails shell and the lite exe.
3. Release round when satisfied: version bump + the GitHub release
   flow per the standing changelog conventions.
