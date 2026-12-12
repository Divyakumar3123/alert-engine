package rule

import (
	"bytes"
	"errors"
	"fmt"

	"go.etcd.io/bbolt"

	"github.com/Divyakumar3123/alert-engine/platform/store"
)

// ErrNotFound means the user has no rule with that id.
var ErrNotFound = errors.New("rule not found")

// Repository keeps rules on disk, sorted by user and then by id, which is by time.
type Repository struct {
	db     *bbolt.DB
	bucket []byte
}

// NewRepository prepares the rules' place in the data file.
func NewRepository(db *bbolt.DB) (*Repository, error) {
	bucket, err := store.Bucket(db, "rules")
	if err != nil {
		return nil, err
	}
	return &Repository{db: db, bucket: bucket}, nil
}

// Save adds a rule inside the caller's transaction.
func (r *Repository) Save(tx *bbolt.Tx, rule *Rule) error {
	saved, err := rule.encode()
	if err != nil {
		return err
	}
	if err := tx.Bucket(r.bucket).Put(store.Key(rule.User, rule.ID), saved); err != nil {
		return fmt.Errorf("save rule %s: %w", rule.ID, err)
	}
	return nil
}

// Delete removes a rule inside the caller's transaction.
func (r *Repository) Delete(tx *bbolt.Tx, rule *Rule) error {
	if err := tx.Bucket(r.bucket).Delete(store.Key(rule.User, rule.ID)); err != nil {
		return fmt.Errorf("delete rule %s: %w", rule.ID, err)
	}
	return nil
}

// All returns every rule.
func (r *Repository) All() ([]*Rule, error) { return r.find(nil) }

// ByUser returns one user's rules, oldest first.
func (r *Repository) ByUser(user string) ([]*Rule, error) { return r.find(store.Prefix(user)) }

// Get returns one rule of one user, or ErrNotFound.
func (r *Repository) Get(user, id string) (*Rule, error) {
	var rule *Rule
	err := r.db.View(func(tx *bbolt.Tx) error {
		saved := tx.Bucket(r.bucket).Get(store.Key(user, id))
		if saved == nil {
			return ErrNotFound
		}
		var err error
		rule, err = Decode(saved)
		return err
	})
	return rule, err
}

func (r *Repository) find(prefix []byte) ([]*Rule, error) {
	rules := []*Rule{}
	err := r.db.View(func(tx *bbolt.Tx) error {
		cursor := tx.Bucket(r.bucket).Cursor()
		for key, saved := cursor.Seek(prefix); key != nil && bytes.HasPrefix(key, prefix); key, saved = cursor.Next() {
			rule, err := Decode(saved)
			if err != nil {
				return err
			}
			rules = append(rules, rule)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read rules: %w", err)
	}
	return rules, nil
}
