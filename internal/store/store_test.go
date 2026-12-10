package store_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv/taskstore"
	"github.com/a2aproject/a2a-go/v2/integrations/executor/a2aacp"

	"github.com/axpace/axpace/internal/store"
)

func newTask(id, ctxID string, st a2a.TaskState) *a2a.Task {
	return &a2a.Task{ID: a2a.TaskID(id), ContextID: ctxID, Status: a2a.TaskStatus{State: st},
		History: []*a2a.Message{a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("안녕"))}}
}

func TestTasksSurviveReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "axpace.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ts := db.Tasks("alpha")
	v, err := ts.Create(ctx, newTask("t1", "c1", a2a.TaskStateSubmitted))
	if err != nil || v != 1 {
		t.Fatalf("create: %v %v", v, err)
	}
	if _, err := ts.Create(ctx, newTask("t1", "c1", a2a.TaskStateSubmitted)); !errors.Is(err, taskstore.ErrTaskAlreadyExists) {
		t.Fatalf("duplicate create: %v", err)
	}
	done := newTask("t1", "c1", a2a.TaskStateCompleted)
	if v, err = ts.Update(ctx, &taskstore.UpdateRequest{Task: done, PrevVersion: 1}); err != nil || v != 2 {
		t.Fatalf("update: %v %v", v, err)
	}
	if _, err := ts.Update(ctx, &taskstore.UpdateRequest{Task: done, PrevVersion: 1}); !errors.Is(err, taskstore.ErrConcurrentModification) {
		t.Fatalf("stale update: %v", err)
	}
	if _, err := db.Tasks("beta").Get(ctx, "t1"); !errors.Is(err, a2a.ErrTaskNotFound) {
		t.Fatalf("other agent sees task: %v", err)
	}
	if err := db.Sessions("alpha").Put(ctx, "c1", a2aacp.Session{ID: "s1"}); err != nil {
		t.Fatal(err)
	}
	db.Close()

	db, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	got, err := db.Tasks("alpha").Get(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != 2 || got.Task.Status.State != a2a.TaskStateCompleted || len(got.Task.History) != 1 {
		t.Fatalf("reopened task = %+v", got)
	}
	sess, ok, err := db.Sessions("alpha").Get(ctx, "c1")
	if err != nil || !ok || sess.ID != "s1" {
		t.Fatalf("session = %+v %v %v", sess, ok, err)
	}
	if _, ok, _ := db.Sessions("beta").Get(ctx, "c1"); ok {
		t.Fatal("session leaked to another agent")
	}
}

func TestListAndFailUnfinished(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "axpace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ts := db.Tasks("alpha")
	for _, tk := range []*a2a.Task{
		newTask("a", "c1", a2a.TaskStateCompleted),
		newTask("b", "c1", a2a.TaskStateWorking),
		newTask("c", "c2", a2a.TaskStateInputRequired),
	} {
		if _, err := ts.Create(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Tasks("beta").Create(ctx, newTask("d", "c3", a2a.TaskStateCompleted)); err != nil {
		t.Fatal(err)
	}

	resp, err := ts.List(ctx, &a2a.ListTasksRequest{ContextID: "c1", PageSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	if resp.TotalSize != 2 || len(resp.Tasks) != 1 || resp.NextPageToken == "" {
		t.Fatalf("page 1 = %+v", resp)
	}
	resp2, err := ts.List(ctx, &a2a.ListTasksRequest{ContextID: "c1", PageSize: 1, PageToken: resp.NextPageToken})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp2.Tasks) != 1 || resp2.Tasks[0].ID == resp.Tasks[0].ID || resp2.NextPageToken != "" {
		t.Fatalf("page 2 = %+v", resp2)
	}

	inbox, err := db.Find(ctx, store.Query{State: a2a.TaskStateInputRequired})
	if err != nil || len(inbox) != 1 || inbox[0].Task.ID != "c" || inbox[0].Agent != "alpha" {
		t.Fatalf("inbox = %+v %v", inbox, err)
	}

	n, err := db.FailUnfinished(ctx, "허브 재시작")
	if err != nil || n != 2 {
		t.Fatalf("FailUnfinished = %d %v", n, err)
	}
	at, err := db.Get(ctx, "b")
	if err != nil || at.Task.Status.State != a2a.TaskStateFailed || at.Agent != "alpha" {
		t.Fatalf("b after restart = %+v %v", at, err)
	}
	all, _ := db.Find(ctx, store.Query{})
	if len(all) != 4 {
		t.Fatalf("all = %d", len(all))
	}
}
