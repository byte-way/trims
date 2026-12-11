package app

import (
	"net"
	"testing"
)

// The favicon fetcher uses the shared list instead of its shorter copy.
func TestFaviconClientBlocksSharedSSRFList(t *testing.T) {
	for _, s := range []string{"100.64.0.1", "100.100.100.200", "0.1.2.3", "198.18.0.1", "64:ff9b::a9fe:a9fe", "2002:a00:1::1", "169.254.169.254", "127.0.0.1"} {
		if !isBlockedIP(net.ParseIP(s)) {
			t.Errorf("isBlockedIP(%s) = false, want true", s)
		}
	}
	if isBlockedIP(net.ParseIP("93.184.216.34")) {
		t.Error("isBlockedIP blocked a public address")
	}
}
