package web

import (
	"fmt"
	"testing"

	"github.com/cespare/xxhash/v2"
)

// TestAssetHashes_MatchEmbeddedAssets asserts the content-addressing contract
// for every embedded asset: its hash equals xxhash64 of the bytes served under
// it.
func TestAssetHashes_MatchEmbeddedAssets(t *testing.T) {
	for name, a := range map[string]struct {
		hash  string
		bytes func() []byte
	}{
		"CSS":        {CSSHash, CSSBytes},
		"JavaScript": {JSHash, JSBytes},
		"icon":       {IconHash, IconBytes},
	} {
		bytes := a.bytes()
		if len(bytes) == 0 {
			t.Fatalf("embedded %s asset is empty", name)
		}
		if want := fmt.Sprintf("%016x", xxhash.Sum64(bytes)); a.hash != want {
			t.Errorf("%s hash = %q, want xxhash of the asset %q", name, a.hash, want)
		}
	}
}
