package identity

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestKeyRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub.key")
	priv, err := GenerateKey(path)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadKey(path)
	if err != nil {
		t.Fatal(err)
	}
	if !priv.Equal(loaded) {
		t.Fatal("loaded key differs")
	}
	id := HubIDOf(priv)
	if !strings.HasPrefix(id, "hub:") || len(id) != len("hub:")+16 {
		t.Fatalf("hub id = %q", id)
	}
	if _, err := GenerateKey(path); err == nil {
		t.Fatal("GenerateKey overwrote an existing key")
	}
}
