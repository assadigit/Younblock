package engine_test

// preflight_test.go — host-runnable tests for the connect-time internet
// preflight (docs/DECISIONS.md D124): a connect run verifies actual
// internet reachability BEFORE the start gate and the listener, a failed
// check lands in the ordinary failure path (phase "error" with the typed
// NO_INTERNET code, no listener, nothing to unwind), and the existing
// connect semantics — cancel, second Start, retry-after-recovery — hold
// exactly as before, just one honest step earlier.
//
// The probe's endpoints, timeout, hedge, TLS trust and the interface
// enumeration are all test seams (engine.Options); the fake internet is
// one local HTTPS server that answers /alive instantly and sleeps past
// any probe budget on /dead, so nothing here touches the real network.

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/assadigit/Younblock/internal/engine"
	"github.com/assadigit/Younblock/internal/platform/stub"
)

// preflightNet is the local fake internet: one HTTPS server, two paths —
// /alive answers instantly, /dead sleeps past every probe budget used
// here. Both share the server's certificate, so one trust pool covers
// every endpoint shape these tests need.
type preflightNet struct {
	srv    *httptest.Server
	hits   atomic.Int64
	tlsCfg *tls.Config
}

func newPreflightNet(t *testing.T) *preflightNet {
	t.Helper()
	pn := &preflightNet{}
	pn.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pn.hits.Add(1)
		if r.URL.Path == "/dead" {
			time.Sleep(2 * time.Second) // past every probe timeout used here
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	pn.srv.StartTLS()
	t.Cleanup(pn.srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(pn.srv.Certificate())
	pn.tlsCfg = &tls.Config{RootCAs: pool}
	return pn
}

func (pn *preflightNet) alive() string { return pn.srv.URL + "/alive" }
func (pn *preflightNet) dead() string  { return pn.srv.URL + "/dead" }

// deadProbeEndpoints returns endpoints that refuse connections outright
// (a closed local port): the no-route shape, deterministic on any host.
func deadProbeEndpoints(t *testing.T) []string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return []string{
		"https://127.0.0.1:" + itoa(port) + "/",
		"https://127.0.0.1:" + itoa(port+1) + "/",
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [8]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// newPreflightEngine builds an engine whose native report is UNKNOWN
// (the desktop shape: interface scan + probe decide) with the given probe
// seams, over the shared accept-all fake network.
func newPreflightEngine(t *testing.T, mutate func(*engine.Options)) (*engine.Engine, *stub.Platform) {
	t.Helper()
	dir := t.TempDir()
	plat := stub.NewWithDir(dir)
	plat.SetInternetConnectivity(false, false) // unknown: the engine decides
	net := &fakeNetwork{}
	net.acceptAll(true)
	opts := engine.Options{
		Platform: plat,
		LogDir:   dir + "/logs",
		Checker:  net,
	}
	if mutate != nil {
		mutate(&opts)
	}
	eng, err := engine.New(opts)
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	t.Cleanup(eng.Shutdown)
	return eng, plat
}

// waitForNoInternet waits for the error phase and asserts the typed code.
func waitForNoInternet(t *testing.T, eng *engine.Engine, timeout time.Duration) engine.State {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		st := eng.GetState()
		if st.Phase == engine.PhaseError {
			if st.Error == nil || st.Error.Code != "NO_INTERNET" {
				t.Fatalf("state error = %+v, want the typed NO_INTERNET code", st.Error)
			}
			return st
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("NO_INTERNET error did not arrive within %v (now %s)", timeout, eng.GetState().Phase)
	return engine.State{}
}

// TestPreflightProbeFailBlocksConnect — the router-without-internet and
// every-offline shape: the probe times out on a dead (sleeping) endpoint,
// the run fails through the ordinary path with the typed code, no
// listener was ever started, and the state never claims connected.
func TestPreflightProbeFailBlocksConnect(t *testing.T) {
	pn := newPreflightNet(t)
	eng, _ := newPreflightEngine(t, func(o *engine.Options) {
		o.ProbeEndpoints = []string{pn.dead()}
		o.ProbeTimeout = 300 * time.Millisecond
		o.ProbeTLS = pn.tlsCfg
	})

	if err := eng.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	st := waitForNoInternet(t, eng, 5*time.Second)
	if st.Phase == engine.PhaseOn || st.Phase == engine.PhaseDegraded {
		t.Fatalf("phase = %s: a failed preflight must never read connected", st.Phase)
	}
	if eng.RunningServer() != nil {
		t.Fatal("a listener exists after a failed preflight; the check must precede it")
	}
	if st.Port != 0 {
		t.Fatalf("port = %d after a failed preflight, want 0", st.Port)
	}
}

// TestPreflightRefusedEndpointsFail — the no-route shape (Wi-Fi disabled
// with nothing else): connections are refused outright, every endpoint
// fails, the typed code lands.
func TestPreflightRefusedEndpointsFail(t *testing.T) {
	eng, _ := newPreflightEngine(t, func(o *engine.Options) {
		o.ProbeEndpoints = deadProbeEndpoints(t)
		o.ProbeTimeout = 300 * time.Millisecond
	})

	if err := eng.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForNoInternet(t, eng, 5*time.Second)
}

// TestPreflightSameEngineRetryAfterRecovery — the retry story on ONE
// engine (no restart, the screen's Try Again): the first Start fails
// while the network is down; the network returns; the second Start of
// the SAME engine connects through the ordinary sequence.
func TestPreflightSameEngineRetryAfterRecovery(t *testing.T) {
	pn := newPreflightNet(t)
	var gate atomic.Bool
	gate.Store(true) // offline first
	pn.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pn.hits.Add(1)
		if gate.Load() {
			time.Sleep(2 * time.Second)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	eng, _ := newPreflightEngine(t, func(o *engine.Options) {
		o.ProbeEndpoints = []string{pn.alive()}
		o.ProbeTimeout = 300 * time.Millisecond
		o.ProbeTLS = pn.tlsCfg
	})

	if err := eng.Start(); err != nil {
		t.Fatalf("Start 1: %v", err)
	}
	waitForNoInternet(t, eng, 5*time.Second)

	gate.Store(false) // the network returns
	if err := eng.Start(); err != nil {
		t.Fatalf("Start 2 (Try Again): %v", err)
	}
	st := waitForPhase(t, eng, engine.PhaseOn)
	if st.Port < 1 {
		t.Fatalf("port = %d after the retry, want a real listener", st.Port)
	}
}

// TestPreflightNativeFastPass — a platform whose OS reports validated
// connectivity (Android's NET_CAPABILITY_VALIDATED shape) passes without
// the probe: a dead endpoint list proves the probe never ran.
func TestPreflightNativeFastPass(t *testing.T) {
	eng, plat := newPreflightEngine(t, func(o *engine.Options) {
		o.ProbeEndpoints = deadProbeEndpoints(t)
		o.ProbeTimeout = 300 * time.Millisecond
	})
	plat.SetInternetConnectivity(true, true) // the OS verified internet

	if err := eng.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForPhase(t, eng, engine.PhaseOn)
}

// TestPreflightNativeNoneFailsInstantly — the Android no-network shape
// (Wi-Fi off, not joined, no cellular): the OS's categorical "none"
// fails the run without waiting on the probe — a 10 s probe budget would
// still be spent if the verdict were ignored.
func TestPreflightNativeNoneFailsInstantly(t *testing.T) {
	eng, plat := newPreflightEngine(t, func(o *engine.Options) {
		o.ProbeEndpoints = deadProbeEndpoints(t)
		o.ProbeTimeout = 10 * time.Second
	})
	plat.SetInternetConnectivity(false, true) // the OS knows: no network

	if err := eng.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	start := time.Now()
	waitForNoInternet(t, eng, 2*time.Second)
	if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
		t.Fatalf("native \"none\" took %v to fail; the probe was consulted anyway", elapsed)
	}
}

// TestPreflightNoInterfaceFailsWithoutProbe — Wi-Fi disabled with no
// alternative connection (the interface scan's own case): no usable
// interface at all fails the run even though the probe endpoint is alive
// and answering — the interface check short-circuits the probe.
func TestPreflightNoInterfaceFailsWithoutProbe(t *testing.T) {
	pn := newPreflightNet(t) // /alive is perfectly healthy
	eng, _ := newPreflightEngine(t, func(o *engine.Options) {
		o.ProbeEndpoints = []string{pn.alive()}
		o.ProbeTimeout = 300 * time.Millisecond
		o.ProbeTLS = pn.tlsCfg
		o.ProbeInterfaces = func() ([]net.Interface, error) {
			return nil, nil // nothing exists: Wi-Fi off, no Ethernet, no cellular
		}
	})

	if err := eng.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForNoInternet(t, eng, 5*time.Second)
	if hits := pn.hits.Load(); hits != 0 {
		t.Fatalf("probe hits = %d after an interface-less fail; the scan must short-circuit the probe", hits)
	}
}

// TestPreflightInterfaceEnumerationErrorFailsOpen — a sandbox that cannot
// enumerate interfaces must never manufacture an offline verdict: the
// enumeration error skips the scan and the probe decides.
func TestPreflightInterfaceEnumerationErrorFailsOpen(t *testing.T) {
	pn := newPreflightNet(t)
	eng, _ := newPreflightEngine(t, func(o *engine.Options) {
		o.ProbeEndpoints = []string{pn.alive()}
		o.ProbeTimeout = 300 * time.Millisecond
		o.ProbeTLS = pn.tlsCfg
		o.ProbeInterfaces = func() ([]net.Interface, error) {
			return nil, context.Canceled // any enumeration error
		}
	})

	if err := eng.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForPhase(t, eng, engine.PhaseOn)
}

// TestPreflightStopCancelsQuietly — Stop while the probe is still running
// (the slow-endpoint shape): the phase lands off promptly and the
// abandoned run never flips it afterwards — the canceller owns the
// transition, the D77 rule carried into the preflight.
func TestPreflightStopCancelsQuietly(t *testing.T) {
	pn := newPreflightNet(t)
	eng, _ := newPreflightEngine(t, func(o *engine.Options) {
		o.ProbeEndpoints = []string{pn.dead()}
		o.ProbeTimeout = 3 * time.Second
		o.ProbeTLS = pn.tlsCfg
	})

	if err := eng.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForPhase(t, eng, engine.PhaseConnecting)

	if err := eng.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if st := eng.GetState(); st.Phase != engine.PhaseOff {
		t.Fatalf("phase after Stop = %s, want off", st.Phase)
	}
	// The probe is still sleeping; give the abandoned run a window to
	// misbehave, then assert the phase is still the canceller's.
	time.Sleep(400 * time.Millisecond)
	if st := eng.GetState(); st.Phase != engine.PhaseOff {
		t.Fatalf("phase drifted to %s after Stop (abandoned run touched it)", st.Phase)
	}
}

// TestPreflightSecondStartCancelsThenReconnects — a second Start while
// the first run is still preflighting CANCELS it (the existing lever
// semantics, file 01 §10.5: a second press while connecting is a
// cancel, not a second run); the next Start then connects normally.
func TestPreflightSecondStartCancelsThenReconnects(t *testing.T) {
	pn := newPreflightNet(t)
	var gate atomic.Bool
	gate.Store(true)
	pn.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pn.hits.Add(1)
		if gate.Load() {
			time.Sleep(2 * time.Second)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	eng, _ := newPreflightEngine(t, func(o *engine.Options) {
		o.ProbeEndpoints = []string{pn.alive()}
		o.ProbeTimeout = 3 * time.Second
		o.ProbeTLS = pn.tlsCfg
	})

	if err := eng.Start(); err != nil {
		t.Fatalf("Start 1: %v", err)
	}
	waitForPhase(t, eng, engine.PhaseConnecting)

	// The second press while connecting is the existing cancel: phase off.
	if err := eng.Start(); err != nil {
		t.Fatalf("Start 2: %v", err)
	}
	waitForPhase(t, eng, engine.PhaseOff)
	// The abandoned run never flips the phase afterwards.
	time.Sleep(400 * time.Millisecond)
	if st := eng.GetState(); st.Phase != engine.PhaseOff {
		t.Fatalf("phase drifted to %s (abandoned preflight touched it)", st.Phase)
	}

	// The next press connects normally.
	gate.Store(false)
	if err := eng.Start(); err != nil {
		t.Fatalf("Start 3: %v", err)
	}
	waitForPhase(t, eng, engine.PhaseOn)
}

// TestPreflightStateFlagLifecycle — the state carries preflight=true only
// while a connect run is still inside the check; the flag clears on the
// pass (the emission the Android shell waits for) and on the failure.
// The gated stub (gate_test.go's shape) holds the run AT the start gate
// after the preflight — the exact Android geometry: the preflight-pass
// emission is observable while the VPN consent is still pending.
func TestPreflightStateFlagLifecycle(t *testing.T) {
	pn := newPreflightNet(t)
	var gate atomic.Bool
	gate.Store(true)
	pn.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pn.hits.Add(1)
		if gate.Load() {
			time.Sleep(2 * time.Second)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	dir := t.TempDir()
	plat := &gatedStub{
		Platform: stub.NewWithDir(dir),
		gate:     make(chan struct{}),
		refusal:  make(chan error, 1),
	}
	plat.SetInternetConnectivity(false, false) // unknown: the engine decides
	net := &fakeNetwork{}
	net.acceptAll(true)
	eng, err := engine.New(engine.Options{
		Platform:       plat,
		LogDir:         dir + "/logs",
		Checker:        net,
		ProbeEndpoints: []string{pn.alive()},
		ProbeTimeout:   300 * time.Millisecond,
		ProbeTLS:       pn.tlsCfg,
	})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	t.Cleanup(eng.Shutdown)

	if err := eng.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	// While the probe sleeps, the live state says connecting + preflight.
	deadline := time.Now().Add(2 * time.Second)
	seenFlag := false
	for time.Now().Before(deadline) {
		st := eng.GetState()
		if st.Phase == engine.PhaseConnecting && st.Preflight {
			seenFlag = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !seenFlag {
		t.Fatal("the connecting state never reported preflight=true while the probe ran")
	}
	// The failure clears it: the error state reports no preflight.
	waitForNoInternet(t, eng, 5*time.Second)
	if st := eng.GetState(); st.Preflight {
		t.Fatal("the error state still reports preflight=true")
	}

	// The passing path, held at the platform start gate (the Android
	// shape): the flag clears while the phase STAYS connecting — the
	// emission the shell keys on before it starts the consent flow.
	gate.Store(false)
	if err := eng.Start(); err != nil {
		t.Fatalf("Start 2: %v", err)
	}
	deadline = time.Now().Add(2 * time.Second)
	seenClearedConnecting := false
	for time.Now().Before(deadline) {
		st := eng.GetState()
		if st.Phase == engine.PhaseConnecting && !st.Preflight {
			seenClearedConnecting = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !seenClearedConnecting {
		t.Fatal("the connecting state after the pass never reported preflight=false (the gate-hold is the window where the shell starts the VPN flow)")
	}
	// The gate is still closed: the run honestly holds connecting, never
	// on, with no preflight flag.
	time.Sleep(200 * time.Millisecond)
	if st := eng.GetState(); st.Phase != engine.PhaseConnecting || st.Preflight {
		t.Fatalf("gate-held state = %s preflight=%v, want connecting with no flag", st.Phase, st.Preflight)
	}

	// The consent arrives (the gate opens): the run proceeds to on.
	close(plat.gate)
	st := waitForPhase(t, eng, engine.PhaseOn)
	if st.Preflight {
		t.Fatal("the on state reports preflight=true")
	}
}

// TestPreflightProbeRespectsTimeout — the slow-internet shape: a slow
// endpoint is bounded by the per-attempt timeout, not by the start
// budget; the run's honest answer arrives within a small multiple of it.
func TestPreflightProbeRespectsTimeout(t *testing.T) {
	pn := newPreflightNet(t)
	eng, _ := newPreflightEngine(t, func(o *engine.Options) {
		o.ProbeEndpoints = []string{pn.dead()}
		o.ProbeTimeout = 400 * time.Millisecond
		o.ProbeHedge = 10 * time.Millisecond
		o.ProbeTLS = pn.tlsCfg
	})

	if err := eng.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	start := time.Now()
	waitForNoInternet(t, eng, 5*time.Second)
	if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
		t.Fatalf("failed preflight took %v; the per-attempt timeout must bound it", elapsed)
	}
}

// TestPreflightHedgeFirstSuccessWins — one healthy endpoint among dead
// ones is enough (the any-one-succeeds rule): the fast endpoint answers
// while the dead ones are still sleeping, and the connect proceeds
// without waiting for them.
func TestPreflightHedgeFirstSuccessWins(t *testing.T) {
	pn := newPreflightNet(t)
	eng, _ := newPreflightEngine(t, func(o *engine.Options) {
		o.ProbeEndpoints = []string{pn.dead(), pn.alive(), pn.dead()}
		o.ProbeTimeout = 300 * time.Millisecond
		o.ProbeHedge = 20 * time.Millisecond
		o.ProbeTLS = pn.tlsCfg
	})

	if err := eng.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	st := waitForPhase(t, eng, engine.PhaseOn)
	if st.Port < 1 {
		t.Fatalf("port = %d; the hedged probe should have passed on the live endpoint", st.Port)
	}
}

// TestPreflightSkipsWhenAlreadyOn — the check belongs to a NEW connect
// run: an engine already on (a serving run) is untouched by Start, and
// nothing re-probes mid-session.
func TestPreflightSkipsWhenAlreadyOn(t *testing.T) {
	pn := newPreflightNet(t)
	eng, _ := newPreflightEngine(t, func(o *engine.Options) {
		o.ProbeEndpoints = []string{pn.alive()}
		o.ProbeTimeout = 300 * time.Millisecond
		o.ProbeTLS = pn.tlsCfg
	})

	if err := eng.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForPhase(t, eng, engine.PhaseOn)
	hits := pn.hits.Load()
	if err := eng.Start(); err != nil {
		t.Fatalf("Start 2: %v", err)
	}
	time.Sleep(200 * time.Millisecond)
	if got := pn.hits.Load(); got != hits {
		t.Fatalf("probe hits changed %d -> %d on a Start while already on", hits, got)
	}
}

// TestPreflightCaptivePortalCertFails — the anti-captive-portal proof: a
// server whose certificate the probe does NOT trust (the interception
// shape) fails the endpoint even though the TCP/TLS exchange technically
// completes — certificate verification is the point.
func TestPreflightCaptivePortalCertFails(t *testing.T) {
	pn := newPreflightNet(t)
	eng, _ := newPreflightEngine(t, func(o *engine.Options) {
		o.ProbeEndpoints = []string{pn.alive()}
		o.ProbeTimeout = 300 * time.Millisecond
		o.ProbeHedge = 10 * time.Millisecond
		o.ProbeTLS = &tls.Config{} // trusts only real CAs: the self-signed cert fails
	})

	if err := eng.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForNoInternet(t, eng, 5*time.Second)
}
