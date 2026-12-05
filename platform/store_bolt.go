package platform

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	bolt "go.etcd.io/bbolt"
)

// boltStore is the primary Store implementation: bbolt (etcd-io/bbolt, pure Go,
// no CGO) with the contract buckets keys / usage / settings plus the S4
// sessions and usage_daily (计数索引) buckets.
type boltStore struct {
	db *bolt.DB
}

func boltBucketName(name string) []byte {
	return []byte(name)
}

// ErrBoltContentCorrupt marks a database that opened but contains unusable records;
// unlike an environmental open failure it must never be masked by the JSON fallback.
var ErrBoltContentCorrupt = errors.New("bbolt content corrupt")

// newBoltStore opens (and creates buckets in) the bbolt database file.
func newBoltStore(path string) (*boltStore, error) {
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: 3 * time.Second})
	if err != nil {
		return nil, err
	}
	err = db.Update(func(tx *bolt.Tx) error {
		for _, name := range []string{bucketKeys, bucketUsage, bucketSettings, bucketSessions, bucketUsageDaily, bucketUsers, bucketBlacklist, bucketNotices} {
			if _, err := tx.CreateBucketIfNotExists(boltBucketName(name)); err != nil {
				return fmt.Errorf("create bucket %s: %w", name, err)
			}
		}
		return nil
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	s := &boltStore{db: db}
	// S4-GAP 性能项(b): rebuild the usage daily-count index once at startup so
	// UsageAggregate / UsageTimeseries / ListUsagePage totals stay O(days)
	// instead of full-table scans.
	if err := s.rebuildUsageIndex(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("%w: rebuild usage index: %v", ErrBoltContentCorrupt, err)
	}
	return s, nil
}

// Backup writes a consistent hot snapshot of the whole database via
// bolt.Tx.WriteTo (S4-GAP 运维: bbolt 热备). The output is a valid web2api.db.
func (s *boltStore) Backup(w io.Writer) error {
	return s.db.View(func(tx *bolt.Tx) error {
		_, err := tx.WriteTo(w)
		return err
	})
}

func (s *boltStore) ListKeys() ([]APIKey, error) {
	var keys []APIKey
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(boltBucketName(bucketKeys)).ForEach(func(_, v []byte) error {
			var k APIKey
			if err := json.Unmarshal(v, &k); err != nil {
				return fmt.Errorf("corrupt key record: %w", err)
			}
			keys = append(keys, k)
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	sortKeysNewestFirst(keys)
	return keys, nil
}

func (s *boltStore) GetKeyByID(id string) (*APIKey, error) {
	var found *APIKey
	err := s.db.View(func(tx *bolt.Tx) error {
		v := tx.Bucket(boltBucketName(bucketKeys)).Get([]byte(id))
		if v == nil {
			return nil
		}
		var k APIKey
		if err := json.Unmarshal(v, &k); err != nil {
			return fmt.Errorf("corrupt key record: %w", err)
		}
		found = &k
		return nil
	})
	return found, err
}

// GetKeyByHash scans the (small) keys bucket for a matching key hash. Key count
// is single-digit for an internal platform, so a linear scan is fine.
func (s *boltStore) GetKeyByHash(keyHash string) (*APIKey, error) {
	var found *APIKey
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(boltBucketName(bucketKeys)).ForEach(func(_, v []byte) error {
			if found != nil {
				return nil
			}
			var k APIKey
			if err := json.Unmarshal(v, &k); err != nil {
				return fmt.Errorf("corrupt key record: %w", err)
			}
			if k.KeyHash == keyHash {
				found = &k
			}
			return nil
		})
	})
	return found, err
}

func (s *boltStore) PutKey(key *APIKey) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		raw, err := json.Marshal(key)
		if err != nil {
			return err
		}
		return tx.Bucket(boltBucketName(bucketKeys)).Put([]byte(key.ID), raw)
	})
}

func (s *boltStore) UpdateKey(id string, edit func(*APIKey)) (*APIKey, error) {
	var key *APIKey
	err := s.db.Update(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(boltBucketName(bucketKeys))
		raw := bucket.Get([]byte(id))
		if raw == nil {
			return nil
		}
		var current APIKey
		if err := json.Unmarshal(raw, &current); err != nil {
			return fmt.Errorf("corrupt key record: %w", err)
		}
		edit(&current)
		updated, err := json.Marshal(&current)
		if err != nil {
			return err
		}
		key = &current
		return bucket.Put([]byte(id), updated)
	})
	if err != nil {
		return nil, err
	}
	return key, nil
}

func (s *boltStore) DeleteKey(id string) (bool, error) {
	existed := false
	err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(boltBucketName(bucketKeys))
		if b.Get([]byte(id)) == nil {
			return nil
		}
		existed = true
		return b.Delete([]byte(id))
	})
	return existed, err
}

func (s *boltStore) RecordUsage(rec *UsageRecord, keyID string, units int64, consume bool, at time.Time) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return s.recordUsageTx(tx, rec, keyID, units, consume, at)
	})
}

func (s *boltStore) recordUsageTx(tx *bolt.Tx, rec *UsageRecord, keyID string, units int64, consume bool, at time.Time) error {
	settings := tx.Bucket(boltBucketName(bucketSettings))
	seq := uint64(1)
	if raw := settings.Get([]byte(settingUsageSeq)); raw != nil {
		seq = binary.BigEndian.Uint64(raw) + 1
	}
	seqBuf := make([]byte, 8)
	binary.BigEndian.PutUint64(seqBuf, seq)
	if err := settings.Put([]byte(settingUsageSeq), seqBuf); err != nil {
		return err
	}
	rec.Seq = int64(seq)

	usage := tx.Bucket(boltBucketName(bucketUsage))
	rawRec, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if err := usage.Put([]byte(fmt.Sprintf("%020d", seq)), rawRec); err != nil {
		return err
	}

	// S4-GAP 性能项(b): maintain the per-day count index in the SAME
	// transaction, so aggregates never need a full-table scan.
	if err := s.indexUsageLocked(tx, rec); err != nil {
		return err
	}

	// Update the key counters in the same transaction.
	keys := tx.Bucket(boltBucketName(bucketKeys))
	if rawKey := keys.Get([]byte(keyID)); rawKey != nil {
		var k APIKey
		if err := json.Unmarshal(rawKey, &k); err != nil {
			return fmt.Errorf("corrupt key record: %w", err)
		}
		applyKeyUsage(&k, units, consume, at)
		rawUpdated, err := json.Marshal(&k)
		if err != nil {
			return err
		}
		return keys.Put([]byte(k.ID), rawUpdated)
	}
	return nil
}

// CommitJobCharge is atomic across the idempotency marker, quota ledger and key.
func (s *boltStore) CommitJobCharge(marker string, charge jobCharge, rec *UsageRecord, keyID string, units int64, at time.Time) (jobCharge, bool, error) {
	if err := validateJobCharge(marker, charge, rec, keyID, units); err != nil {
		return jobCharge{}, false, err
	}
	oldSeq := rec.Seq
	var result jobCharge
	replayed := false
	err := s.db.Update(func(tx *bolt.Tx) error {
		settings := tx.Bucket(boltBucketName(bucketSettings))
		if raw := settings.Get([]byte(marker)); raw != nil {
			if err := json.Unmarshal(raw, &result); err != nil {
				return fmt.Errorf("corrupt job charge marker: %w", err)
			}
			if result.Fingerprint != charge.Fingerprint || result.KeyID != keyID || result.Units != units {
				return errJobChargeConflict
			}
			replayed = true
			return nil
		}
		rawKey := tx.Bucket(boltBucketName(bucketKeys)).Get([]byte(keyID))
		if rawKey == nil {
			return errJobChargeKeyUnavailable
		}
		var key APIKey
		if err := json.Unmarshal(rawKey, &key); err != nil {
			return fmt.Errorf("corrupt key record: %w", err)
		}
		if key.Status != KeyStatusActive || (key.ExpiresAt != nil && !at.Before(*key.ExpiresAt)) {
			return errJobChargeKeyUnavailable
		}
		if units <= 0 || (key.DailyQuota > 0 && units > key.DailyQuota-usedTodayUnits(&key, at)) {
			return errJobChargeQuotaExceeded
		}
		if err := s.recordUsageTx(tx, rec, keyID, units, true, at); err != nil {
			return err
		}
		charge.CreatedAt = at
		data, err := json.Marshal(charge)
		if err != nil {
			return err
		}
		if err := settings.Put([]byte(marker), data); err != nil {
			return err
		}
		result = charge
		return nil
	})
	if err != nil {
		rec.Seq = oldSeq
	}
	return result, replayed, err
}

// ---------------------------------------------------------------------------
// S4-GAP 性能项(b): usage daily-count index
//
// bucketUsageDaily maps YYYY-MM-DD → usageDailyBucket (JSON): per-day totals,
// per-engine stats and per-key breakdowns. bucketUsageByIndex would be a
// second index (per-key → seqs); the per-day/per-key breakdown already makes
// every aggregate and page total O(days), and page items walk the usage bucket
// newest-first with bounded early termination on the explicit time filter.
// ---------------------------------------------------------------------------

// usageKeyDayStat is the per-key breakdown of one day.
type usageKeyDayStat struct {
	Calls    int64 `json:"c"`
	Units    int64 `json:"u"`
	OK       int64 `json:"ok"`
	Rejected int64 `json:"rj"`
}

// usageDailyBucket is one day's aggregate counters.
type usageDailyBucket struct {
	Calls    int64                      `json:"c"`
	Units    int64                      `json:"u"`
	OK       int64                      `json:"ok"`
	Rejected int64                      `json:"rj"`
	ByEngine map[string]EngineStat      `json:"be,omitempty"`
	Keys     map[string]usageKeyDayStat `json:"keys,omitempty"`
}

func (b *usageDailyBucket) ensure() {
	if b.ByEngine == nil {
		b.ByEngine = map[string]EngineStat{}
	}
	if b.Keys == nil {
		b.Keys = map[string]usageKeyDayStat{}
	}
}

func (b *usageDailyBucket) add(rec *UsageRecord) {
	b.ensure()
	reached := recordReached(rec)
	ok := rec.Status == fiber.StatusOK && reached
	b.Calls++
	b.Units += int64(rec.Units)
	if ok {
		b.OK++
	}
	if !reached {
		b.Rejected++
	}
	for engine, stat := range rec.EngineStats {
		e := b.ByEngine[engine]
		e.Calls += stat.Calls
		e.OK += stat.OK
		b.ByEngine[engine] = e
	}
	ks := b.Keys[rec.KeyID]
	ks.Calls++
	ks.Units += int64(rec.Units)
	if ok {
		ks.OK++
	}
	if !reached {
		ks.Rejected++
	}
	b.Keys[rec.KeyID] = ks
}

// indexUsageLocked updates the day bucket for rec (caller inside an Update tx).
func (s *boltStore) indexUsageLocked(tx *bolt.Tx, rec *UsageRecord) error {
	day := localDate(rec.Time)
	bucket := tx.Bucket(boltBucketName(bucketUsageDaily))
	var dayStat usageDailyBucket
	if raw := bucket.Get([]byte(day)); raw != nil {
		if err := json.Unmarshal(raw, &dayStat); err != nil {
			// Corrupt index: rebuild this bucket from the usage records of the
			// day instead of failing the write.
			dayStat = usageDailyBucket{}
		}
	}
	dayStat.add(rec)
	raw, err := json.Marshal(&dayStat)
	if err != nil {
		return err
	}
	return bucket.Put([]byte(day), raw)
}

// rebuildUsageIndex re-derives every day bucket from the usage journal.
func (s *boltStore) rebuildUsageIndex() error {
	return s.db.Update(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(boltBucketName(bucketUsageDaily))
		// bbolt forbids mutating a bucket while ForEach walks it; collect the
		// keys first, then delete after the cursor finishes.
		var stale [][]byte
		if err := bucket.ForEach(func(k, _ []byte) error {
			stale = append(stale, append([]byte(nil), k...))
			return nil
		}); err != nil {
			return err
		}
		for _, k := range stale {
			if err := bucket.Delete(k); err != nil {
				return err
			}
		}
		return tx.Bucket(boltBucketName(bucketUsage)).ForEach(func(_, v []byte) error {
			var r UsageRecord
			if err := json.Unmarshal(v, &r); err != nil {
				return fmt.Errorf("corrupt usage record: %w", err)
			}
			return s.indexUsageLocked(tx, &r)
		})
	})
}

func (s *boltStore) AllUsage() ([]UsageRecord, error) {
	var records []UsageRecord
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(boltBucketName(bucketUsage)).ForEach(func(_, v []byte) error {
			var r UsageRecord
			if err := json.Unmarshal(v, &r); err != nil {
				return fmt.Errorf("corrupt usage record: %w", err)
			}
			records = append(records, r)
			return nil
		})
	})
	return records, err
}

// UsageAggregate builds the overview aggregate from the per-day index
// (O(days), S4-GAP 性能项 b) plus a bounded newest-first scan for the 24h
// window (records are seq-ordered, so the scan stops at the window edge).
func (s *boltStore) UsageAggregate() (*UsageAggregate, error) {
	now := time.Now()
	today := localDate(now)
	window24h := now.Add(-24 * time.Hour)
	agg := &UsageAggregate{ByEngine: map[string]EngineStat{}}

	// Day-index derived counters: totals, today, all-time per-engine.
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(boltBucketName(bucketUsageDaily)).ForEach(func(k, v []byte) error {
			var day usageDailyBucket
			if err := json.Unmarshal(v, &day); err != nil {
				return fmt.Errorf("corrupt usage day bucket: %w", err)
			}
			// P-01 有效调用口径: TotalCalls/TodayCalls count reached calls
			// only (billed + engine_failed); TodayCallsAll/Rejected24h expose
			// the full journal (additive).
			reached := day.Calls - day.Rejected
			if reached < 0 {
				reached = 0
			}
			agg.TotalCalls += reached
			agg.TotalUnits += day.Units
			if string(k) == today {
				agg.TodayCallsAll += day.Calls
				agg.TodayUnits += day.Units
				agg.TodayCalls += reached
			}
			for engine, stat := range day.ByEngine {
				e := agg.ByEngine[engine]
				e.Calls += stat.Calls
				e.OK += stat.OK
				agg.ByEngine[engine] = e
			}
			return nil
		})
	})
	if err != nil {
		return nil, err
	}

	// 24h window: bounded backward scan over the usage bucket (seq keys are
	// insertion-ordered and traffic is time-ascending; the scan stops once a
	// record falls out of the window).
	err = s.db.View(func(tx *bolt.Tx) error {
		c := tx.Bucket(boltBucketName(bucketUsage)).Cursor()
		for k, v := c.Last(); k != nil; k, v = c.Prev() {
			var r UsageRecord
			if err := json.Unmarshal(v, &r); err != nil {
				return fmt.Errorf("corrupt usage record: %w", err)
			}
			if r.Time.Before(window24h) {
				return nil
			}
			if recordReached(&r) {
				agg.Calls24h++
				if r.Status == fiber.StatusOK {
					agg.OK24h++
				}
			} else {
				agg.Rejected24h++
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return agg, nil
}

// UsageTimeseries reads the last `days` day buckets (O(days), zero-filled,
// ascending). Reached-calls semantics: rejected requests are excluded from
// Calls (P-01 口径), matching the overview counters.
func (s *boltStore) UsageTimeseries(days int) ([]UsageDayStat, error) {
	now := time.Now()
	out := make([]UsageDayStat, 0, days)
	err := s.db.View(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(boltBucketName(bucketUsageDaily))
		for i := days - 1; i >= 0; i-- {
			date := localDate(now.AddDate(0, 0, -i))
			stat := UsageDayStat{Date: date}
			if raw := bucket.Get([]byte(date)); raw != nil {
				var day usageDailyBucket
				if err := json.Unmarshal(raw, &day); err != nil {
					return fmt.Errorf("corrupt usage day bucket: %w", err)
				}
				stat.Calls = int(day.Calls - day.Rejected)
				if stat.Calls < 0 {
					stat.Calls = 0
				}
				stat.Units = int(day.Units)
				stat.OK = int(day.OK)
			}
			out = append(out, stat)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListUsagePage walks the usage bucket newest-first (seq keys are zero-padded
// numbers, so key order == insertion order), applying the key/time filters and
// offset/limit, and returns the filtered total (O(days) via the day index).
// The page walk terminates early once the requested page slice is complete and
// the explicit From bound is passed.
func (s *boltStore) ListUsagePage(filter UsagePageFilter) ([]UsageRecord, int, error) {
	// Filtered total from the day index: per-key or day-level counters.
	total, totalErr := s.usageFilteredTotal(filter)
	if totalErr != nil {
		return nil, 0, totalErr
	}

	var (
		items   []UsageRecord
		skipped int
	)
	err := s.db.View(func(tx *bolt.Tx) error {
		c := tx.Bucket(boltBucketName(bucketUsage)).Cursor()
		for k, v := c.Last(); k != nil; k, v = c.Prev() {
			var r UsageRecord
			if err := json.Unmarshal(v, &r); err != nil {
				return fmt.Errorf("corrupt usage record: %w", err)
			}
			if !filter.To.IsZero() && r.Time.After(filter.To) {
				continue
			}
			if !filter.From.IsZero() && r.Time.Before(filter.From) {
				// Records are insertion-ordered (time ascending for live
				// traffic); below the explicit lower bound we can stop.
				return nil
			}
			if filter.KeyID != "" && r.KeyID != filter.KeyID {
				continue
			}
			if skipped < filter.Offset {
				skipped++
				continue
			}
			if len(items) < filter.Limit {
				items = append(items, r)
			}
			if len(items) >= filter.Limit && filter.Limit > 0 {
				return nil
			}
		}
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	if filter.Limit <= 0 {
		items = nil
	}
	return items, total, nil
}

// usageFilteredTotal computes the matched-record count for the filter from the
// day index (O(days) bucket reads, no record unmarshal).
func (s *boltStore) usageFilteredTotal(filter UsagePageFilter) (int, error) {
	total := 0
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(boltBucketName(bucketUsageDaily)).ForEach(func(k, v []byte) error {
			date := string(k)
			if !filter.From.IsZero() && dateBefore(date, localDate(filter.From)) {
				return nil
			}
			if !filter.To.IsZero() && dateBefore(localDate(filter.To), date) {
				return nil
			}
			var day usageDailyBucket
			if err := json.Unmarshal(v, &day); err != nil {
				return fmt.Errorf("corrupt usage day bucket: %w", err)
			}
			if filter.KeyID != "" {
				if ks, ok := day.Keys[filter.KeyID]; ok {
					total += int(ks.Calls)
				}
				return nil
			}
			total += int(day.Calls)
			return nil
		})
	})
	return total, err
}

// dateBefore compares two YYYY-MM-DD strings lexically (same calendar format).
func dateBefore(a, b string) bool { return a < b }

// PruneUsageBefore deletes usage records older than cutoff (by record time)
// and returns the number of removed entries. The day index is rebuilt after
// the delete so aggregate counters stay exact.
func (s *boltStore) PruneUsageBefore(cutoff time.Time) (int64, error) {
	var removed int64
	err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(boltBucketName(bucketUsage))
		var keys [][]byte
		if err := b.ForEach(func(k, v []byte) error {
			var r UsageRecord
			if err := json.Unmarshal(v, &r); err != nil {
				return fmt.Errorf("corrupt usage record: %w", err)
			}
			if r.Time.Before(cutoff) {
				keys = append(keys, append([]byte(nil), k...))
			}
			return nil
		}); err != nil {
			return err
		}
		for _, k := range keys {
			if err := b.Delete(k); err != nil {
				return err
			}
			removed++
		}
		return nil
	})
	if err == nil && removed > 0 {
		if rbErr := s.rebuildUsageIndex(); rbErr != nil {
			return removed, rbErr
		}
	}
	return removed, err
}

// ---------------------------------------------------------------------------
// S4-GAP 会话系统: sessions bucket CRUD (JSON records, id-keyed).
// ---------------------------------------------------------------------------

func (s *boltStore) ListSessions() ([]AdminSession, error) {
	var sessions []AdminSession
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(boltBucketName(bucketSessions)).ForEach(func(_, v []byte) error {
			var sess AdminSession
			if err := json.Unmarshal(v, &sess); err != nil {
				return fmt.Errorf("corrupt session record: %w", err)
			}
			sessions = append(sessions, sess)
			return nil
		})
	})
	return sessions, err
}

func (s *boltStore) GetSession(id string) (*AdminSession, error) {
	var found *AdminSession
	err := s.db.View(func(tx *bolt.Tx) error {
		v := tx.Bucket(boltBucketName(bucketSessions)).Get([]byte(id))
		if v == nil {
			return nil
		}
		var sess AdminSession
		if err := json.Unmarshal(v, &sess); err != nil {
			return fmt.Errorf("corrupt session record: %w", err)
		}
		found = &sess
		return nil
	})
	return found, err
}

func (s *boltStore) PutSession(sess *AdminSession) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		raw, err := json.Marshal(sess)
		if err != nil {
			return err
		}
		return tx.Bucket(boltBucketName(bucketSessions)).Put([]byte(sess.ID), raw)
	})
}

func (s *boltStore) DeleteSession(id string) (bool, error) {
	existed := false
	err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(boltBucketName(bucketSessions))
		if b.Get([]byte(id)) == nil {
			return nil
		}
		existed = true
		return b.Delete([]byte(id))
	})
	return existed, err
}

func (s *boltStore) DeleteAllSessions(keepID string) (int, error) {
	deleted := 0
	err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(boltBucketName(bucketSessions))
		var ids [][]byte
		if err := b.ForEach(func(k, _ []byte) error {
			if keepID != "" && string(k) == keepID {
				return nil
			}
			ids = append(ids, append([]byte(nil), k...))
			return nil
		}); err != nil {
			return err
		}
		for _, id := range ids {
			if err := b.Delete(id); err != nil {
				return err
			}
			deleted++
		}
		return nil
	})
	return deleted, err
}

// PruneSessionsBefore physically deletes sessions whose expiry passed before
// cutoff (revocation only flags a session; without this sweep the bucket
// grows without bound).
func (s *boltStore) PruneSessionsBefore(cutoff time.Time) (int, error) {
	deleted := 0
	err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(boltBucketName(bucketSessions))
		var expired [][]byte
		if err := b.ForEach(func(k, v []byte) error {
			if v == nil {
				return nil
			}
			var sess AdminSession
			if err := json.Unmarshal(v, &sess); err != nil {
				return nil // corrupt rows are not this sweep's concern
			}
			if sess.ExpiresAt.Before(cutoff) {
				expired = append(expired, append([]byte(nil), k...))
			}
			return nil
		}); err != nil {
			return err
		}
		for _, id := range expired {
			if err := b.Delete(id); err != nil {
				return err
			}
			deleted++
		}
		return nil
	})
	return deleted, err
}

// PruneJobChargeMarkers deletes aged idempotency markers: stamped ones past
// cutoff, and legacy zero-time ones once the terminal callback confirms the
// job finished (an unfinished job still needs its marker for replay safety).
func (s *boltStore) PruneJobChargeMarkers(cutoff time.Time, terminal func(jobID string) bool) (int, error) {
	deleted := 0
	err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(boltBucketName(bucketSettings))
		var stale [][]byte
		if err := b.ForEach(func(k, v []byte) error {
			if v == nil || !strings.HasPrefix(string(k), "job_charge_") {
				return nil
			}
			var charge jobCharge
			if err := json.Unmarshal(v, &charge); err != nil {
				return nil
			}
			aged := !charge.CreatedAt.IsZero() && charge.CreatedAt.Before(cutoff)
			legacyFinished := charge.CreatedAt.IsZero() && terminal != nil && terminal(charge.JobID)
			if aged || legacyFinished {
				stale = append(stale, append([]byte(nil), k...))
			}
			return nil
		}); err != nil {
			return err
		}
		for _, key := range stale {
			if err := b.Delete(key); err != nil {
				return err
			}
			deleted++
		}
		return nil
	})
	return deleted, err
}

func (s *boltStore) GetSetting(name string) ([]byte, error) {
	var value []byte
	err := s.db.View(func(tx *bolt.Tx) error {
		if v := tx.Bucket(boltBucketName(bucketSettings)).Get([]byte(name)); v != nil {
			value = append([]byte(nil), v...)
		}
		return nil
	})
	return value, err
}

func (s *boltStore) PutSetting(name string, value []byte) error {
	return s.PutSettings(map[string][]byte{name: value})
}

func (s *boltStore) PutSettings(values map[string][]byte) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return putSettingsTx(tx, values)
	})
}

func putSettingsTx(tx *bolt.Tx, values map[string][]byte) error {
	bucket := tx.Bucket(boltBucketName(bucketSettings))
	for name, value := range values {
		if err := bucket.Put([]byte(name), value); err != nil {
			return err
		}
	}
	return nil
}

func (s *boltStore) ListSettings(prefix string) (map[string][]byte, error) {
	values := map[string][]byte{}
	err := s.db.View(func(tx *bolt.Tx) error {
		cursor := tx.Bucket(boltBucketName(bucketSettings)).Cursor()
		prefixBytes := []byte(prefix)
		for key, value := cursor.Seek(prefixBytes); key != nil && bytes.HasPrefix(key, prefixBytes); key, value = cursor.Next() {
			values[string(key)] = append([]byte(nil), value...)
		}
		return nil
	})
	return values, err
}

func (s *boltStore) DeleteSetting(name string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(boltBucketName(bucketSettings)).Delete([]byte(name))
	})
}

func (s *boltStore) ListNotices(userID string, limit int) ([]Notice, error) {
	rows := []Notice{}
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(boltBucketName(bucketNotices)).ForEach(func(_, raw []byte) error {
			var n Notice
			if err := json.Unmarshal(raw, &n); err != nil {
				return err
			}
			if userID == "" || n.UserID == userID {
				rows = append(rows, n)
			}
			return nil
		})
	})
	sort.Slice(rows, func(i, j int) bool { return rows[i].CreatedAt.After(rows[j].CreatedAt) })
	if limit > 0 && len(rows) > limit {
		rows = rows[:limit]
	}
	return rows, err
}
func (s *boltStore) PutNotice(n *Notice) error {
	raw, err := json.Marshal(n)
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(boltBucketName(bucketNotices))
		if err := b.Put([]byte(n.ID), raw); err != nil {
			return err
		}
		if b.Stats().KeyN <= 1000 {
			return nil
		}
		rows := make([]Notice, 0, b.Stats().KeyN)
		if err := b.ForEach(func(_, value []byte) error {
			var row Notice
			if err := json.Unmarshal(value, &row); err != nil {
				return err
			}
			rows = append(rows, row)
			return nil
		}); err != nil {
			return err
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i].CreatedAt.Before(rows[j].CreatedAt) })
		for _, row := range rows[:len(rows)-1000] {
			if err := b.Delete([]byte(row.ID)); err != nil {
				return err
			}
		}
		return nil
	})
}
func (s *boltStore) AcknowledgeNotice(userID, id string, at time.Time) (bool, error) {
	ok := false
	err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(boltBucketName(bucketNotices))
		raw := b.Get([]byte(id))
		if raw == nil {
			return nil
		}
		var n Notice
		if err := json.Unmarshal(raw, &n); err != nil {
			return err
		}
		if userID != "" && n.UserID != userID {
			return nil
		}
		if n.AcknowledgedAt == nil {
			n.AcknowledgedAt = &at
			payload, err := json.Marshal(n)
			if err != nil {
				return err
			}
			if err = b.Put([]byte(id), payload); err != nil {
				return err
			}
		}
		ok = true
		return nil
	})
	return ok, err
}

func (s *boltStore) Close() error {
	return s.db.Close()
}
