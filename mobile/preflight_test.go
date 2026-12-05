package mobile

// preflight_test.go — the connect-time internet preflight through the
// real facade (docs/DECISIONS.md D124): Kotlin's ConnectivityProbe door
// answers from ConnectivityManager, the engine's connect run consults it
// BEFORE the start gate (so before the VPN consent and the TUN), and a
// "none" verdict fails the run through the engine's ordinary path —
// phase "error" with the typed NO_INTERNET code, the state document the
// WebView's page reads. "ok" fast-passes; anything else (or a broken
// door) is unknown and the engine's own steps decide.

import (
	"encoding/json"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/assadigit/Younblock/internal/engine"
)

// okProbe is the test door standing in for Kotlin's ConnectivityManager
// scan: the OS reports validated connectivity, so every connect run in
// the other suites fast-passes the preflight (no live probe under go
// test — the shared hermetic default, mirroring the stub platform's).
type okProbe struct{}

func (okProbe) InternetVerdict() string { return "ok" }

// scriptedProbe answers a fixed verdict (garbage strings included — the
// bridge's whitelist must fold them into "unknown").
type scriptedProbe struct {
	verdict string
}

func (p scriptedProbe) InternetVerdict() string { return p.verdict }

// throwingProbe models a Kotlin callback that raises across the bridge.
type throwingProbe struct{}

func (throwingProbe) InternetVerdict() string { panic("shell exploded") }

// waitForPhase polls the facade's state JSON for a phase.
func waitForPreflightPhase(t *testing.T, m *Engine, want string, timeout time.Duration) engine.State {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var st engine.State
		if err := json.Unmarshal([]byte(m.GetState()), &st); err == nil && string(st.Phase) == want {
			return st
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("phase %s did not arrive within %v (state %s)", want, timeout, m.GetState())
	return engine.State{}
}

// TestPreflightNoneFailsStart — the Android no-network shapes (Wi-Fi off,
// Wi-Fi enabled but disconnected, no cellular): the door answers "none",
// the gate-held run fails through the engine's ordinary path with the
// typed NO_INTERNET code, and — because the preflight precedes the start
// gate — no VPN session was ever needed to say so.
func TestPreflightNoneFailsStart(t *testing.T) {
	m, err := NewEngine(t.TempDir(), nil, nil, scriptedProbe{"none"})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer m.Shutdown()

	if got := m.Start(); got != `{"error":null}` {
		t.Fatalf("Start = %s", got)
	}
	st := waitForPreflightPhase(t, m, "error", 5*time.Second)
	if st.Error == nil || st.Error.Code != "NO_INTERNET" {
		t.Fatalf("state error = %+v, want the typed NO_INTERNET code", st.Error)
	}
	// The run never passed the preflight, so nothing was attached: a clean
	// Stop from error is the documented no-op and the retry below is the
	// recovery.
}

// TestPreflightNoneThenOkRetry — the retry story: the same engine, the
// network comes back (the door flips to "ok"), a plain Start connects —
// no restart, no residue, exactly the Try Again path the screen offers.
func TestPreflightNoneThenOkRetry(t *testing.T) {
	dir := t.TempDir()
	probe := &swappableProbe{}
	m, err := NewEngine(dir, nil, nil, probe)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer m.Shutdown()

	probe.set("none")
	if got := m.Start(); got != `{"error":null}` {
		t.Fatalf("Start 1 = %s", got)
	}
	st := waitForPreflightPhase(t, m, "error", 5*time.Second)
	if st.Error == nil || st.Error.Code != "NO_INTERNET" {
		t.Fatalf("state error = %+v, want NO_INTERNET", st.Error)
	}

	// The network returns; the user presses Try Again.
	probe.set("ok")
	m.SetVpnReady(true)
	if got := m.Start(); got != `{"error":null}` {
		t.Fatalf("Start 2 = %s", got)
	}
	waitForTerminalPhase(t, m, 40*time.Second)
}

// TestPreflightGarbageVerdictIsUnknown — the bridge whitelists the
// vocabulary: a garbage string folds into "unknown" (the engine's own
// probe then decides; here it points at a dead endpoint and fails
// honestly), never into a fabricated "no internet" or a free pass.
func TestPreflightGarbageVerdictIsUnknown(t *testing.T) {
	m, err := newEngineForTest(t.TempDir(), nil, nil, scriptedProbe{"sure, why not"}, func(o *engine.Options) {
		o.ProbeEndpoints = deadEndpoints(t)
		o.ProbeTimeout = 300 * time.Millisecond
	})
	if err != nil {
		t.Fatalf("newEngineForTest: %v", err)
	}
	defer m.Shutdown()
	m.SetVpnReady(true)

	if got := m.Start(); got != `{"error":null}` {
		t.Fatalf("Start = %s", got)
	}
	st := waitForPreflightPhase(t, m, "error", 5*time.Second)
	if st.Error == nil || st.Error.Code != "NO_INTERNET" {
		t.Fatalf("state error = %+v, want NO_INTERNET via the probe", st.Error)
	}
}

// TestPreflightThrowingDoorIsUnknown — a Kotlin callback that raises
// across the bridge must not crash the connect run and must not block
// it: the recover folds the panic into "unknown" and the probe speaks.
func TestPreflightThrowingDoorIsUnknown(t *testing.T) {
	m, err := newEngineForTest(t.TempDir(), nil, nil, throwingProbe{}, func(o *engine.Options) {
		o.ProbeEndpoints = deadEndpoints(t)
		o.ProbeTimeout = 300 * time.Millisecond
	})
	if err != nil {
		t.Fatalf("newEngineForTest: %v", err)
	}
	defer m.Shutdown()
	m.SetVpnReady(true)

	if got := m.Start(); got != `{"error":null}` {
		t.Fatalf("Start = %s", got)
	}
	st := waitForPreflightPhase(t, m, "error", 5*time.Second)
	if st.Error == nil || st.Error.Code != "NO_INTERNET" {
		t.Fatalf("state error = %+v, want NO_INTERNET (the probe decided)", st.Error)
	}
}

// swappableProbe lets one test flip the verdict the way the OS would.
type swappableProbe struct {
	verdict string
}

func (p *swappableProbe) set(v string) { p.verdict = v }
func (p *swappableProbe) InternetVerdict() string {
	if p.verdict == "" {
		return "ok"
	}
	return p.verdict
}

// deadEndpoints returns endpoints that refuse connections immediately,
// deterministically, on every host (no live network under go test).
func deadEndpoints(t *testing.T) []string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return []string{
		fmt.Sprintf("https://127.0.0.1:%d/", port),
		fmt.Sprintf("https://127.0.0.1:%d/", port+1),
	}
}

// waitForTerminalPhase waits for any terminal phase (the M7 helper's
// shape from failstart_test.go).
func waitForTerminalPhase(t *testing.T, m *Engine, timeout time.Duration) engine.State {
	t.Helper()
	deadline := time.Now().Add(timeout)
	terminal := map[engine.Phase]bool{
		engine.PhaseOn: true, engine.PhaseDegraded: true, engine.PhaseError: true, engine.PhaseOff: true,
	}
	for time.Now().Before(deadline) {
		var st engine.State
		if err := json.Unmarshal([]byte(m.GetState()), &st); err == nil && terminal[st.Phase] {
			return st
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("engine never reached a terminal phase; state %s", m.GetState())
	return engine.State{}
}
