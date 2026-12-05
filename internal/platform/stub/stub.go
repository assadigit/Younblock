// Package stub is the no-op platform adapter used on Linux and in tests:
// it records every call so everything else is testable (file 01, section 8).
package stub

import (
	"context"
	"os"
	"path/filepath"
	"sync"

	"github.com/assadigit/Younblock/internal/config"
	"github.com/assadigit/Younblock/internal/engine"
)

// AttachCall records one Attach invocation.
type AttachCall struct {
	Port int
	Mode config.Mode
}

// NoticeCall records one Notify invocation.
type NoticeCall struct {
	Kind engine.NoticeKind
	Text string
}

// Platform implements engine.Platform doing nothing but recording calls.
type Platform struct {
	mu          sync.Mutex
	dir         string
	attachCalls []AttachCall
	ensureCalls []AttachCall
	detachCalls int
	autostarts  []bool
	notices     []NoticeCall
	restores    int

	// connectivity (D124): the stub's answer to the internet preflight's
	// native report. Default (true, true) — the stub's pretend network
	// is the test fabric, and the tests fake connectivity at the
	// health-check level, so the live HTTPS probe never runs under
	// `go test`. SetInternetConnectivity overrides it (the preflight's
	// own tests and the Linux init-failure fallback set unknown, so the
	// engine's interface scan and probe decide).
	connReachable bool
	connKnown     bool
}

// New returns a stub platform using the default config directory.
func New() *Platform {
	dir := ""
	if base, err := os.UserConfigDir(); err == nil {
		dir = filepath.Join(base, config.AppName)
	}
	return &Platform{dir: dir}
}

// NewWithDir returns a stub platform with an explicit config directory
// (tests pass a temp folder).
func NewWithDir(dir string) *Platform {
	return &Platform{dir: dir, connReachable: true, connKnown: true}
}

// Name reports "stub".
func (p *Platform) Name() string { return "stub" }

// Capabilities reports nothing supported.
func (p *Platform) Capabilities() engine.Capabilities {
	return engine.Capabilities{}
}

// DialControl returns nil (desktop; no socket protection needed).
func (p *Platform) DialControl() engine.ControlFunc { return nil }

// Attach records the call.
func (p *Platform) Attach(port int, s config.Settings) error {
	p.mu.Lock()
	p.attachCalls = append(p.attachCalls, AttachCall{Port: port, Mode: s.Mode})
	p.mu.Unlock()
	return nil
}

// EnsureAttached records the check and reports "nothing to rewrite".
func (p *Platform) EnsureAttached(port int, s config.Settings) (bool, error) {
	p.mu.Lock()
	p.ensureCalls = append(p.ensureCalls, AttachCall{Port: port, Mode: s.Mode})
	p.mu.Unlock()
	return false, nil
}

// Detach records the call.
func (p *Platform) Detach() error {
	p.mu.Lock()
	p.detachCalls++
	p.mu.Unlock()
	return nil
}

// SetAutostart records the call.
func (p *Platform) SetAutostart(enabled bool) error {
	p.mu.Lock()
	p.autostarts = append(p.autostarts, enabled)
	p.mu.Unlock()
	return nil
}

// Notify records the call.
func (p *Platform) Notify(kind engine.NoticeKind, text string) {
	p.mu.Lock()
	p.notices = append(p.notices, NoticeCall{Kind: kind, Text: text})
	p.mu.Unlock()
}

// ConfigDir returns the configured directory.
func (p *Platform) ConfigDir() string { return p.dir }

// RestoreProxy records the call and succeeds.
func (p *Platform) RestoreProxy() error {
	p.mu.Lock()
	p.restores++
	p.mu.Unlock()
	return nil
}

// SetInternetConnectivity overrides the stub's native connectivity
// verdict (engine.ConnectivityReporter, D124). Tests drive the
// preflight's step machine through it; the Linux adapter's
// init-failure fallback sets (false, false) — unknown — so real users
// in that corner still get the engine's own interface scan and probe.
func (p *Platform) SetInternetConnectivity(reachable, known bool) {
	p.mu.Lock()
	p.connReachable, p.connKnown = reachable, known
	p.mu.Unlock()
}

// InternetConnectivity implements engine.ConnectivityReporter: the
// stub's pretend network reports "connected and verified" by default
// (see the field's comment for why), whatever a caller last set.
func (p *Platform) InternetConnectivity(ctx context.Context) (reachable, known bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.connReachable, p.connKnown
}

// AttachCalls returns the recorded Attach calls.
func (p *Platform) AttachCalls() []AttachCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]AttachCall(nil), p.attachCalls...)
}

// EnsureCalls returns the recorded EnsureAttached calls.
func (p *Platform) EnsureCalls() []AttachCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]AttachCall(nil), p.ensureCalls...)
}

// DetachCalls returns how many times Detach ran.
func (p *Platform) DetachCalls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.detachCalls
}

// Autostarts returns the recorded autostart changes.
func (p *Platform) Autostarts() []bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]bool(nil), p.autostarts...)
}

// Notices returns the recorded notifications.
func (p *Platform) Notices() []NoticeCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]NoticeCall(nil), p.notices...)
}

// Restores returns how many times RestoreProxy ran.
func (p *Platform) Restores() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.restores
}
