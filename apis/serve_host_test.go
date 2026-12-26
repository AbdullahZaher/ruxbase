package apis

import "testing"

func TestServerAddrToHostPrintsOpenableHosts(t *testing.T) {
	for addr, expected := range map[string]string{
		"":                  "127.0.0.1",
		":http":             "127.0.0.1",
		"example.com:https": "127.0.0.1",
		"0.0.0.0:8090":      "127.0.0.1:8090",
		"[::]:8090":         "127.0.0.1:8090",
		":8090":             "127.0.0.1:8090",
		"127.0.0.1:8090":    "127.0.0.1:8090",
		"10.1.2.3:80":       "10.1.2.3:80",
		"[::1]:8090":        "[::1]:8090",
	} {
		if result := serverAddrToHost(addr); result != expected {
			t.Errorf("%q: expected %q, got %q", addr, expected, result)
		}
	}
}
