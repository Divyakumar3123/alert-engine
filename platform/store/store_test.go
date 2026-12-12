package store

import (
	"bytes"
	"path/filepath"
	"testing"

	"go.etcd.io/bbolt"
)

func TestPrefixEndsAtPartBoundary(t *testing.T) {
	for _, tc := range []struct {
		prefix, key []byte
		want        bool
	}{
		{Prefix("ann"), Key("ann", "rule", "1"), true},
		{Prefix("ann"), Key("anna", "rule", "1"), false},
		{Prefix("ann", "1"), Key("ann", "1", "BTC/USD"), true},
		{Prefix("ann", "1"), Key("ann", "10", "BTC/USD"), false},
	} {
		if bytes.HasPrefix(tc.key, tc.prefix) != tc.want {
			t.Errorf("key %q with prefix %q, want match=%t", tc.key, tc.prefix, tc.want)
		}
	}
}

func TestReopenKeepsSavedValue(t *testing.T) {
	file := filepath.Join(t.TempDir(), "new", "engine.db")
	db, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	key := Key("ann", "rule")
	bucket, err := Bucket(db, "rules")
	if err == nil {
		err = db.Update(func(tx *bbolt.Tx) error {
			return tx.Bucket(bucket).Put(key, []byte("active"))
		})
	}
	if closeErr := db.Close(); closeErr != nil || err != nil {
		t.Fatalf("write: %v, close: %v", err, closeErr)
	}

	reopened, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	if err := reopened.View(func(tx *bbolt.Tx) error {
		b := tx.Bucket(bucket)
		if b == nil {
			t.Error("rules bucket missing after reopen")
		} else if got := b.Get(key); string(got) != "active" {
			t.Errorf("after reopen got %q, want active", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
