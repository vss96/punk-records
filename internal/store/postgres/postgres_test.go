package postgres

import "testing"

func TestSupportsIterativeScan(t *testing.T) {
	for v, want := range map[string]bool{
		"0.7.4": false, "0.5.1": false, "0.8.0": true, "0.8": true, "0.10.1": true, "1.0.0": true, "": false, "dev": false,
	} {
		if got := supportsIterativeScan(v); got != want {
			t.Errorf("supportsIterativeScan(%q) = %v, want %v", v, got, want)
		}
	}
}
