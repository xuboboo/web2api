package platform

import (
	"path/filepath"
	"testing"

	bolt "go.etcd.io/bbolt"
)

func TestRebuildUsageIndexRemovesAllStaleDayKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.db")
	s, err := newBoltStore(path)
	if err != nil {
		t.Fatal(err)
	}
	err = s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(boltBucketName(bucketUsageDaily))
		for _, day := range []string{"2026-12-01", "2026-12-02", "2026-12-03", "2026-12-04"} {
			if err := b.Put([]byte(day), []byte("stale")); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := newBoltStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	count := 0
	if err := reopened.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(boltBucketName(bucketUsageDaily)).ForEach(func(_, _ []byte) error {
			count++
			return nil
		})
	}); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("stale usage_daily keys survived rebuild: %d", count)
	}
}
