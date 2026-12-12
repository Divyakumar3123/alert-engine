package alert

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"time"

	"go.etcd.io/bbolt"

	"github.com/Divyakumar3123/alert-engine/platform/store"
)

// Repository keeps alerts on disk, sorted by user and then by the time they were detected. Memory holds none of them.
type Repository struct {
	db     *bbolt.DB
	bucket []byte
}

// NewRepository prepares the alerts' place in the data file.
func NewRepository(db *bbolt.DB) (*Repository, error) {
	bucket, err := store.Bucket(db, "alerts")
	if err != nil {
		return nil, err
	}
	return &Repository{db: db, bucket: bucket}, nil
}

// Save adds an alert inside the caller's transaction, so it is kept together with the state that says the rule has fired.
func (r *Repository) Save(tx *bbolt.Tx, a Alert) error {
	saved, err := json.Marshal(a)
	if err != nil {
		return fmt.Errorf("save alert %s: %w", a.ID, err)
	}
	bucket := tx.Bucket(r.bucket)
	number, err := bucket.NextSequence() // keeps the order of alerts detected at the same moment
	if err != nil {
		return fmt.Errorf("save alert %s: %w", a.ID, err)
	}
	if err := bucket.Put(binary.BigEndian.AppendUint64(position(a.User, a.Detected), number), saved); err != nil {
		return fmt.Errorf("save alert %s: %w", a.ID, err)
	}
	return nil
}

// Since returns a user's alerts detected at or after a moment, oldest first, as the JSON they were saved in.
func (r *Repository) Since(user string, since time.Time) ([]json.RawMessage, error) {
	alerts := []json.RawMessage{}
	prefix := store.Prefix(user)
	err := r.db.View(func(tx *bbolt.Tx) error {
		cursor := tx.Bucket(r.bucket).Cursor()
		for key, saved := cursor.Seek(position(user, since)); bytes.HasPrefix(key, prefix); key, saved = cursor.Next() {
			alerts = append(alerts, bytes.Clone(saved)) // the bytes belong to the transaction
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read alerts: %w", err)
	}
	return alerts, nil
}

// position is where a moment is in a user's alerts. The time is a fixed-size number, because times as text do not sort
// correctly when they have different numbers of decimals.
func position(user string, at time.Time) []byte {
	nanos := int64(0)
	if at.After(time.Unix(0, 0)) {
		nanos = at.UnixNano()
	}
	return binary.BigEndian.AppendUint64(store.Prefix(user), uint64(nanos))
}
