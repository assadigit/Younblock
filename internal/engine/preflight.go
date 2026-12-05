package engine

// preflight.go — the connect-time internet preflight (docs/DECISIONS.md
// D124): before a connect run opens the listener (and, on Android, before
// the VPN start gate — so the check rides the underlying network, never
// the app's own TUN), the engine verifies that the device actually has a
// working internet connection. An offline press of Connect must fail
// honestly with the typed NO_INTERNET code — never a misleading
// "Connected", never a zombie recovery loop for a connection that was
// never established.
//
// The check is three steps, cheapest and most authoritative first:
//
//  1. The platform's native report (engine.ConnectivityReporter). Android
//     answers through the Kotlin shell's ConnectivityManager scan; the
//     stub answers "known reachable" (its pretend network is the test
//     fabric). A known verdict in either direction is the whole answer.
//  2. An active network connection must exist at all: any non-loopback
//     interface that is up and holds an address. An interface that is up
//     is NOT internet (a router without internet keeps the interface up)
//     — this step only fast-fails the "nothing exists" case.
//  3. Actual reachability: the hedged HTTPS probe over the configured
//     endpoints. Any one completed TLS+HTTP exchange (any status — the
//     certificate verification is what a captive portal cannot forge)
//     proves the internet is reachable; every endpoint failing within the
//     short per-attempt timeout is the only hard "no internet" verdict
//     the engine itself ever issues.
//
// The preflight runs OUTSIDE the start budget (its own probe bound, like
// the platform start gate's hold): a permission dialog is not a network
// failure, and neither is a 4-second probe on a dead network. The phase
// honestly reads "connecting" throughout — the state carries
// preflight=true so the Android shell holds the VPN service start until
// the verdict (a failed preflight must not create a VPN session at all).

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/assadigit/Younblock/internal/config"
)

// errNoInternet is the preflight's typed failure: no working internet
// connection. mapErrorCode turns it into the UI error code NO_INTERNET
// and failStart walks it through the ordinary failure path — phase
// "error" with the typed code, the state emitted, no listener started,
// nothing to unwind.
var errNoInternet = errors.New("no internet connection")

// preflightInternet runs the connect-time connectivity check. It returns
// nil when the device has working internet, errNoInternet when it does
// not, and the ctx error only when the run was cancelled while checking
// (the canceller owns the phase transition; the caller exits quietly).
func (e *Engine) preflightInternet(ctx context.Context) error {
	// Step 1 — the platform's native report. Fail open: a platform that
	// cannot tell (or a door that refuses) falls through to the engine's
	// own steps below.
	if reporter, ok := e.platform.(ConnectivityReporter); ok {
		reachable, known := e.nativeConnectivity(ctx, reporter)
		if known {
			if reachable {
				e.logger.Info("internet preflight: the OS reports validated connectivity")
				return nil
			}
			e.logger.Info("internet preflight: the OS reports no usable network")
			return errNoInternet
		}
	}

	// Step 2 — an active network connection must exist at all. This is a
	// fast-fail for the "no network anywhere" case only: an interface
	// that is up says nothing about the internet behind it, so it never
	// passes the preflight by itself.
	active, measurable := e.anyActiveInterface()
	if measurable && !active {
		e.logger.Info("internet preflight: no active network interface")
		return errNoInternet
	}

	// Step 3 — verify actual reachability with the hedged HTTPS probe.
	if e.probeInternet(ctx) {
		e.logger.Info("internet preflight: probe succeeded")
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	e.logger.Info("internet preflight: probe failed on every endpoint")
	return errNoInternet
}

// nativeConnectivity asks the platform's reporter, bounded by ctx: a
// door that hangs cannot hold the connect — it degrades to "unknown"
// and the engine's own probe decides. A panic inside a shell-provided
// door (a throwing callback across the mobile bridge) is recovered the
// same way: fail open, let the probe speak.
func (e *Engine) nativeConnectivity(ctx context.Context, reporter ConnectivityReporter) (reachable, known bool) {
	type verdict struct{ reachable, known bool }
	ch := make(chan verdict, 1)
	go func() {
		defer func() {
			_ = recover() // a broken door never blocks a connect: unknown
		}()
		r, k := reporter.InternetConnectivity(ctx)
		ch <- verdict{r, k}
	}()
	select {
	case v := <-ch:
		return v.reachable, v.known
	case <-ctx.Done():
		return false, false
	}
}

// anyActiveInterface reports whether any non-loopback network interface
// is up with an address attached, and whether the enumeration itself was
// usable at all (an enumeration error fails open — measurable=false — so
// a sandbox that cannot list interfaces never manufactures an offline
// verdict; the probe decides instead).
func (e *Engine) anyActiveInterface() (active, measurable bool) {
	lister := e.opts.ProbeInterfaces
	if lister == nil {
		lister = net.Interfaces
	}
	ifaces, err := lister()
	if err != nil {
		return false, false
	}
	views := make([]ifaceView, len(ifaces))
	for i := range ifaces {
		addrs, addrErr := ifaces[i].Addrs()
		if addrErr != nil {
			addrs = nil // one interface's address failure skips that interface
		}
		views[i] = ifaceView{
			up:       ifaces[i].Flags&net.FlagUp != 0,
			loopback: ifaces[i].Flags&net.FlagLoopback != 0,
			addrs:    len(addrs),
		}
	}
	return hasUsableView(views), true
}

// ifaceView is one interface reduced to what the scan decides on — the
// shape that keeps the decision pure (net.Interface.Addrs talks to the
// operating system; the decision itself must not).
type ifaceView struct {
	up       bool
	loopback bool
	addrs    int
}

// hasUsableView is the interface scan's pure decision: an interface
// counts when it is up, is not the loopback, and holds at least one
// address. Ethernet, Wi-Fi, virtual adapters — the scan is deliberately
// type-blind (the probe, not the adapter type, is what decides about the
// internet), which is also why it supports Ethernet exactly as well as
// Wi-Fi.
func hasUsableView(views []ifaceView) bool {
	for i := range views {
		if views[i].up && !views[i].loopback && views[i].addrs > 0 {
			return true
		}
	}
	return false
}

// probeInternet verifies actual internet reachability: HEAD requests to
// the configured HTTPS endpoints, hedged (the first goes alone, the rest
// stagger in), the first completed exchange wins, and every endpoint is
// bounded by the short per-attempt timeout. A response with ANY status
// code counts — after a verified TLS handshake, something real on the
// internet answered, and a captive portal cannot forge the certificate.
func (e *Engine) probeInternet(ctx context.Context) bool {
	endpoints := e.opts.ProbeEndpoints
	if len(endpoints) == 0 {
		endpoints = config.InternetProbeEndpoints
	}
	timeout := config.InternetProbeTimeout
	if e.opts.ProbeTimeout > 0 {
		timeout = e.opts.ProbeTimeout
	}
	hedge := config.InternetProbeHedge
	if e.opts.ProbeHedge > 0 {
		hedge = e.opts.ProbeHedge
	}
	client := &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			// Direct connections only: the probe must never ride a proxy
			// (the local proxy does not exist yet, and the user's own
			// environment proxy settings would turn an offline check into
			// a proxy check).
			Proxy: nil,
			// Fresh TLS: certificate verification IS the captive-portal
			// detection, so the defaults are the point. Tests inject a
			// trust pool through ProbeTLS for local fake endpoints.
			TLSClientConfig: e.opts.ProbeTLS,
		},
	}
	return hedgedProbe(ctx, client, endpoints, hedge)
}

// hedgedProbe races the endpoints with a stagger and returns on the
// first completed HTTP exchange. Redirects are not followed (a 301 is a
// completed exchange; chasing it would only spend the budget), and the
// body is drained-and-closed immediately (nothing is downloaded).
func hedgedProbe(ctx context.Context, client *http.Client, endpoints []string, hedge time.Duration) bool {
	if len(endpoints) == 0 {
		return false
	}
	var (
		wg      sync.WaitGroup
		once    sync.Once
		success = make(chan struct{})
	)
	for i, endpoint := range endpoints {
		wg.Add(1)
		go func(endpoint string, delay time.Duration) {
			defer wg.Done()
			// The stagger: endpoint 0 leaves immediately; the rest join one
			// hedge interval apart, and every goroutine stands down the
			// moment one exchange completes.
			if delay > 0 {
				timer := time.NewTimer(delay)
				defer timer.Stop()
				select {
				case <-timer.C:
				case <-ctx.Done():
					return
				case <-success:
					return
				}
			} else {
				select {
				case <-ctx.Done():
					return
				case <-success:
					return
				default:
				}
			}
			if err := probeOnce(ctx, client, endpoint); err == nil {
				once.Do(func() { close(success) })
			}
		}(endpoint, time.Duration(i)*hedge)
	}
	wg.Wait()
	select {
	case <-success:
		return true
	default:
		return false
	}
}

// probeOnce performs one endpoint attempt. Any HTTP response — any
// status code — is success; only a transport-level failure (DNS,
// timeout, refused, unreachable, certificate) fails the endpoint.
func probeOnce(ctx context.Context, client *http.Client, endpoint string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, endpoint, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// Drain at most a token amount purely so the connection can be reused
	// or closed cleanly; the probe deliberately reads no real content.
	if resp.Body != nil {
		buf := make([]byte, 512)
		_, _ = resp.Body.Read(buf)
	}
	return nil
}

// preflightPass clears the preflight flag and re-emits the connecting
// state: the verdict is in, the run is about to proceed (the start gate,
// the listener), and the Android shell — which held the VPN service
// start while preflight was true — starts the consent/service flow on
// this event.
func (e *Engine) preflightPass() {
	e.mu.Lock()
	if e.preflight {
		e.preflight = false
	}
	e.mu.Unlock()
	e.emitState()
}
