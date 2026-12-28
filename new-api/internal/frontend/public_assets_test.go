package frontend

import (
	"bytes"
	"path/filepath"
	"testing"
)

func TestPublicAssets(t *testing.T) {
	a, err := Load(filepath.Join("..", "..", "static"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []Theme{a.Default, a.Classic} {
		if !bytes.Contains(s.Index, []byte("https://github.com/QuantumNous/new-api")) {
			t.Fatal("missing attribution")
		}
	}
}
