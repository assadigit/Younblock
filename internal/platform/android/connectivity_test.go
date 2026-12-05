package android

// connectivity_test.go — the native connectivity door (D124, the
// connect-time internet preflight's engine.ConnectivityReporter half):
// the adapter forwards the shell's verdict verbatim, a nil door reports
// unknown (the engine's own probe decides), and the adapter still
// satisfies the interface so the engine's type assertion finds it.

import (
	"context"
	"testing"
	"time"
)

func TestInternetConnectivityNilDoorIsUnknown(t *testing.T) {
	p := New(Options{})
	reachable, known := p.InternetConnectivity(context.Background())
	if known {
		t.Fatalf("nil door = (%v, %v); a shell that never wired the door must read as unknown, never a verdict", reachable, known)
	}
}

func TestInternetConnectivityForwardsDoor(t *testing.T) {
	cases := []struct {
		name          string
		door          ConnectivityFunc
		wantReachable bool
		wantKnown     bool
	}{
		{
			name:          "validated network (ok)",
			door:          func() (bool, bool) { return true, true },
			wantReachable: true,
			wantKnown:     true,
		},
		{
			name:      "no network at all (none)",
			door:      func() (bool, bool) { return false, true },
			wantKnown: true,
		},
		{
			name: "unvalidated network (unknown)",
			door: func() (bool, bool) { return false, false },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := New(Options{Connectivity: tc.door})
			reachable, known := p.InternetConnectivity(context.Background())
			if reachable != tc.wantReachable || known != tc.wantKnown {
				t.Fatalf("InternetConnectivity() = (%v, %v), want (%v, %v)",
					reachable, known, tc.wantReachable, tc.wantKnown)
			}
		})
	}
}

// The interface assertion: the engine's optional-capability lookup
// (platform.(engine.ConnectivityReporter)) must find the adapter — this
// mirrors the engine-side type assertion with the engine's own shape so
// a rename on either side fails here first.
func TestConnectivityReporterAsserts(t *testing.T) {
	var p interface{} = New(Options{})
	reporter, ok := p.(interface {
		InternetConnectivity(ctx context.Context) (bool, bool)
	})
	if !ok {
		t.Fatal("the android adapter does not satisfy the reporter shape the engine asserts")
	}
	_, _ = reporter.InternetConnectivity(context.Background())
}

// A slow door is bounded: the engine wraps the call site itself
// (preflight.go's nativeConnectivity), so the adapter's own contract is
// just "forward verbatim" — but the plumbing here proves the door is
// consulted at all: a door that never returns within the context still
// yields unknown through the ENGINE's bound (that behavior is covered by
// the engine suite); this test keeps the adapter honest about the call.
func TestConnectivityDoorIsConsulted(t *testing.T) {
	called := make(chan struct{}, 1)
	p := New(Options{Connectivity: func() (bool, bool) {
		called <- struct{}{}
		return true, true
	}})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if reachable, known := p.InternetConnectivity(ctx); !reachable || !known {
		t.Fatalf("InternetConnectivity() = (%v, %v), want the door's (true, true)", reachable, known)
	}
	select {
	case <-called:
	default:
		t.Fatal("the door was never consulted")
	}
}
