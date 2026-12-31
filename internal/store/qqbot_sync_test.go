package store

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
)

func TestQQBotPendingDeleteKeysPersistAcrossRestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "qqbot-pending.db")
	st, err := Open(ctx, path, testStoreKey)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	keys, err := st.ListQQBotPendingDeleteKeys(ctx)
	if err != nil {
		t.Fatalf("ListQQBotPendingDeleteKeys(empty) error = %v", err)
	}
	if len(keys) != 0 {
		t.Fatalf("initial pending keys = %v, want empty", keys)
	}
	if err := st.ReplaceQQBotPendingDeleteKeys(ctx, []string{"acct-b:true", "acct-a:false", "acct-a:false", " "}); err != nil {
		t.Fatalf("ReplaceQQBotPendingDeleteKeys() error = %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	st, err = Open(ctx, path, testStoreKey)
	if err != nil {
		t.Fatalf("Open(after restart) error = %v", err)
	}
	defer st.Close()
	keys, err = st.ListQQBotPendingDeleteKeys(ctx)
	if err != nil {
		t.Fatalf("ListQQBotPendingDeleteKeys(after restart) error = %v", err)
	}
	want := []string{"acct-a:false", "acct-b:true"}
	if !reflect.DeepEqual(keys, want) {
		t.Fatalf("pending keys after restart = %v, want %v", keys, want)
	}
	if err := st.ReplaceQQBotPendingDeleteKeys(ctx, nil); err != nil {
		t.Fatalf("ReplaceQQBotPendingDeleteKeys(empty) error = %v", err)
	}
	keys, err = st.ListQQBotPendingDeleteKeys(ctx)
	if err != nil {
		t.Fatalf("ListQQBotPendingDeleteKeys(cleared) error = %v", err)
	}
	if len(keys) != 0 {
		t.Fatalf("cleared pending keys = %v, want empty", keys)
	}
}
