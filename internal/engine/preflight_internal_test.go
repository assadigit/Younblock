package engine

// preflight_internal_test.go — the interface scan's pure decision, tested
// inside the package (the external suite covers the wired path through
// the Options seams). Up, non-loopback, addressed interfaces count; down,
// loopback and bare ones do not; Ethernet and Wi-Fi count identically
// because the decision never sees the media type.

import "testing"

func TestHasUsableView(t *testing.T) {
	cases := []struct {
		name  string
		views []ifaceView
		want  bool
	}{
		{"none", nil, false},
		{"down only", []ifaceView{{up: false, loopback: false, addrs: 2}}, false},
		{"loopback only", []ifaceView{{up: true, loopback: true, addrs: 2}}, false},
		{"up but bare", []ifaceView{{up: true, loopback: false, addrs: 0}}, false},
		{"up and addressed (wifi shape)", []ifaceView{{up: true, loopback: false, addrs: 1}}, true},
		{"up and addressed (ethernet shape)", []ifaceView{{up: true, loopback: false, addrs: 3}}, true},
		{"loopback first, real second", []ifaceView{
			{up: true, loopback: true, addrs: 2},
			{up: true, loopback: false, addrs: 1},
		}, true},
		{"down and loopback only", []ifaceView{
			{up: false, loopback: false, addrs: 1},
			{up: true, loopback: true, addrs: 1},
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := hasUsableView(tc.views); got != tc.want {
				t.Fatalf("hasUsableView(%+v) = %v, want %v", tc.views, got, tc.want)
			}
		})
	}
}
