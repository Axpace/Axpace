package store_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv/push"

	"github.com/axpace/axpace/internal/store"
)

func TestPushConfigStorePersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "axpace.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	ps := db.PushConfigs("artist", func(cfg *a2a.PushConfig) error {
		if cfg.URL == "http://forbidden" {
			return errors.New("blocked url")
		}
		return nil
	})

	if _, err := ps.Save(ctx, "t1", &a2a.PushConfig{URL: "http://forbidden"}); err == nil {
		t.Fatal("expected validator error")
	}
	saved, err := ps.Save(ctx, "t1", &a2a.PushConfig{URL: "https://caller.example.com/axpace/push/t1", Token: "tok-1"})
	if err != nil {
		t.Fatal(err)
	}
	if saved.ID == "" || saved.TaskID != "t1" {
		t.Fatalf("saved = %+v", saved)
	}
	got, err := ps.Get(ctx, "t1", saved.ID)
	if err != nil || got.URL != saved.URL || got.Token != "tok-1" {
		t.Fatalf("Get = %+v, %v", got, err)
	}
	db.Close()

	// Reopen DB and verify push config survived restart.
	db2, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	ps2 := db2.PushConfigs("artist", nil)
	list, err := ps2.List(ctx, "t1")
	if err != nil || len(list) != 1 || list[0].Token != "tok-1" {
		t.Fatalf("List after reopen = %+v, %v", list, err)
	}
	if err := ps2.Delete(ctx, "t1", saved.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := ps2.Get(ctx, "t1", saved.ID); !errors.Is(err, push.ErrPushConfigNotFound) {
		t.Fatalf("Get after delete = %v, want ErrPushConfigNotFound", err)
	}
}

func TestRemoteLinkPushToken(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "axpace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := db.PutLink(ctx, store.RemoteLink{
		LocalTask:     "lt-1",
		LocalContext:  "lc-1",
		PeerAgent:     "duet",
		RemoteTask:    "rt-1",
		RemoteContext: "rc-1",
		PushToken:     "secret-push-token",
	}); err != nil {
		t.Fatal(err)
	}
	// Updating without PushToken preserves existing PushToken.
	if err := db.PutLink(ctx, store.RemoteLink{
		LocalTask:     "lt-1",
		LocalContext:  "lc-1",
		PeerAgent:     "duet",
		RemoteTask:    "rt-1",
		RemoteContext: "rc-1",
	}); err != nil {
		t.Fatal(err)
	}
	link, ok, err := db.Link(ctx, "lt-1")
	if err != nil || !ok || link.PushToken != "secret-push-token" {
		t.Fatalf("Link = %+v, ok=%v, err=%v", link, ok, err)
	}
}
