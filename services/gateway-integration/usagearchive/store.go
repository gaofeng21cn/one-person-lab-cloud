// Package usagearchive reads sanitized monthly Gateway usage archives and
// renders the customer-facing CSV. It deliberately has no dependency on the
// Cloud owner store or the Gateway provider client.
package usagearchive

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

var (
	// ErrNotFound reports a missing archived object without exposing a provider
	// status or storage path to the caller.
	ErrNotFound = errors.New("usage archive object not found")
)

const (
	maxCachedRecordEntries  = 4
	maxCachedRecordSliceLen = 20_000
)

// RecordStreamer is an optional Store capability that decodes and yields
// archived rows one by one without buffering an entire month in memory.
type RecordStreamer interface {
	StreamUserMonthRecords(ctx context.Context, userID, month string, emit func(Record) error) error
}
// Store is the replaceable read-only archive surface used by Gateway usage
// reads and exports.
type Store interface {
	ListUserMonths(ctx context.Context, userID string) ([]string, error)
	ReadUserMonthSummary(ctx context.Context, userID, month string) (*MonthSummary, error)
	ReadUserMonthRecords(ctx context.Context, userID, month string) ([]Record, error)
}

// Record is one sanitized 14-column archive row.
type Record struct {
	CreatedAt           time.Time
	APIKeyID            string
	APIKeyName          string
	Model               string
	InputTokens         int64
	OutputTokens        int64
	CacheReadTokens     int64
	CacheCreationTokens int64
	ActualCostUSDMicros int64
	InboundEndpoint     string
	FirstTokenMS        *int64
	DurationMS          *int64
	RequestID           string
	RequestType         string
}

// MonthSummary is the sanitized aggregate published with each monthly archive.
type MonthSummary struct {
	SchemaVersion            int                   `json:"schema_version"`
	Month                    string                `json:"month"`
	Timezone                 string                `json:"timezone"`
	UserID                   string                `json:"user_id"`
	TotalRequests            int64                 `json:"total_requests"`
	TotalInputTokens         int64                 `json:"total_input_tokens"`
	TotalOutputTokens        int64                 `json:"total_output_tokens"`
	TotalCacheReadTokens     int64                 `json:"total_cache_read_tokens"`
	TotalCacheCreationTokens int64                 `json:"total_cache_creation_tokens"`
	TotalTokens              int64                 `json:"total_tokens"`
	TotalActualCostUSDMicros string                `json:"total_actual_cost_usd_micros"`
	MinCreatedAt             string                `json:"min_created_at"`
	MaxCreatedAt             string                `json:"max_created_at"`
	ByKey                    map[string]KeySummary `json:"by_key"`
}

// KeySummary is one API Key's share of a monthly summary.
type KeySummary struct {
	APIKeyID                 string `json:"api_key_id"`
	APIKeyName               string `json:"api_key_name"`
	TotalRequests            int64  `json:"total_requests"`
	TotalInputTokens         int64  `json:"total_input_tokens"`
	TotalOutputTokens        int64  `json:"total_output_tokens"`
	TotalCacheReadTokens     int64  `json:"total_cache_read_tokens"`
	TotalCacheCreationTokens int64  `json:"total_cache_creation_tokens"`
	TotalTokens              int64  `json:"total_tokens"`
	TotalActualCostUSDMicros string `json:"total_actual_cost_usd_micros"`
}

// CachedStore bounds repeated reads during page navigation and a following
// export. TTL is intentionally short: archives are immutable, but the cache is
// still a convenience rather than another durable source of truth.
type CachedStore struct {
	store      Store
	ttl        time.Duration
	maxEntries int

	mu            sync.Mutex
	entries       map[string]cacheEntry
	recordEntries map[string]cacheEntry
}

type cacheEntry struct {
	expires time.Time
	months  []string
	summary *MonthSummary
	records []Record
}

func NewCachedStore(store Store, ttl time.Duration, maxEntries int) *CachedStore {
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	if maxEntries <= 0 {
		maxEntries = 256
	}
	return &CachedStore{
		store:         store,
		ttl:           ttl,
		maxEntries:    maxEntries,
		entries:       make(map[string]cacheEntry),
		recordEntries: make(map[string]cacheEntry),
	}
}

func (c *CachedStore) ListUserMonths(ctx context.Context, userID string) ([]string, error) {
	key := "months:" + userID
	if entry, ok := c.get(key); ok {
		return append([]string(nil), entry.months...), nil
	}
	months, err := c.store.ListUserMonths(ctx, userID)
	if err != nil {
		return nil, err
	}
	months = normalizeMonths(months)
	c.put(key, cacheEntry{months: append([]string(nil), months...)})
	return append([]string(nil), months...), nil
}

func (c *CachedStore) ReadUserMonthSummary(ctx context.Context, userID, month string) (*MonthSummary, error) {
	key := "summary:" + userID + ":" + month
	if entry, ok := c.get(key); ok {
		summary := cloneSummary(entry.summary)
		return summary, nil
	}
	summary, err := c.store.ReadUserMonthSummary(ctx, userID, month)
	if err != nil {
		return nil, err
	}
	summary = cloneSummary(summary)
	c.put(key, cacheEntry{summary: cloneSummary(summary)})
	return summary, nil
}

func (c *CachedStore) ReadUserMonthRecords(ctx context.Context, userID, month string) ([]Record, error) {
	key := "records:" + userID + ":" + month
	if entry, ok := c.getRecord(key); ok {
		return cloneRecords(entry.records), nil
	}
	records, err := c.store.ReadUserMonthRecords(ctx, userID, month)
	if err != nil {
		return nil, err
	}
	records = normalizeRecords(records)
	if len(records) <= maxCachedRecordSliceLen {
		c.putRecord(key, cacheEntry{records: cloneRecords(records)})
	}
	return cloneRecords(records), nil
}

// StreamUserMonthRecords streams archived rows directly when the backing store
// supports streaming, falling back to ReadUserMonthRecords otherwise.
func (c *CachedStore) StreamUserMonthRecords(ctx context.Context, userID, month string, emit func(Record) error) error {
	key := "records:" + userID + ":" + month
	if entry, ok := c.getRecord(key); ok {
		for _, record := range entry.records {
			if err := emit(cloneRecord(record)); err != nil {
				return err
			}
		}
		return nil
	}
	if streamer, ok := c.store.(RecordStreamer); ok {
		return streamer.StreamUserMonthRecords(ctx, userID, month, emit)
	}
	records, err := c.ReadUserMonthRecords(ctx, userID, month)
	if err != nil {
		return err
	}
	for _, record := range records {
		if err := emit(record); err != nil {
			return err
		}
	}
	return nil
}

func (c *CachedStore) getRecord(key string) (cacheEntry, bool) {
	return getCacheMapEntry(&c.mu, c.recordEntries, key)
}

func (c *CachedStore) putRecord(key string, entry cacheEntry) {
	putCacheMapEntry(&c.mu, c.recordEntries, key, entry, maxCachedRecordEntries, c.ttl)
}

func (c *CachedStore) get(key string) (cacheEntry, bool) {
	return getCacheMapEntry(&c.mu, c.entries, key)
}

func (c *CachedStore) put(key string, entry cacheEntry) {
	putCacheMapEntry(&c.mu, c.entries, key, entry, c.maxEntries, c.ttl)
}

func getCacheMapEntry(mu *sync.Mutex, store map[string]cacheEntry, key string) (cacheEntry, bool) {
	mu.Lock()
	defer mu.Unlock()
	entry, ok := store[key]
	if !ok {
		return cacheEntry{}, false
	}
	if !time.Now().Before(entry.expires) {
		delete(store, key)
		return cacheEntry{}, false
	}
	return entry, true
}

func putCacheMapEntry(mu *sync.Mutex, store map[string]cacheEntry, key string, entry cacheEntry, limit int, ttl time.Duration) {
	mu.Lock()
	defer mu.Unlock()
	now := time.Now()
	for oldKey, old := range store {
		if !now.Before(old.expires) {
			delete(store, oldKey)
		}
	}
	if len(store) >= limit {
		var oldestKey string
		var oldest time.Time
		for oldKey, old := range store {
			if oldestKey == "" || old.expires.Before(oldest) {
				oldestKey, oldest = oldKey, old.expires
			}
		}
		if oldestKey != "" {
			delete(store, oldestKey)
		}
	}
	entry.expires = now.Add(ttl)
	store[key] = entry
}

func normalizeMonths(months []string) []string {
	seen := make(map[string]bool, len(months))
	out := make([]string, 0, len(months))
	for _, month := range months {
		if !validMonth(month) || seen[month] {
			continue
		}
		seen[month] = true
		out = append(out, month)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(out)))
	return out
}

func normalizeRecords(records []Record) []Record {
	out := append([]Record(nil), records...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].RequestID > out[j].RequestID
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	seen := make(map[string]bool, len(out))
	deduped := out[:0]
	for _, record := range out {
		if record.RequestID != "" && seen[record.RequestID] {
			continue
		}
		if record.RequestID != "" {
			seen[record.RequestID] = true
		}
		deduped = append(deduped, record)
	}
	return deduped
}

func cloneRecord(record Record) Record {
	if record.FirstTokenMS != nil {
		value := *record.FirstTokenMS
		record.FirstTokenMS = &value
	}
	if record.DurationMS != nil {
		value := *record.DurationMS
		record.DurationMS = &value
	}
	return record
}

func cloneRecords(records []Record) []Record {
	out := append([]Record(nil), records...)
	for i := range out {
		out[i] = cloneRecord(out[i])
	}
	return out
}

func cloneSummary(summary *MonthSummary) *MonthSummary {
	if summary == nil {
		return nil
	}
	out := *summary
	if summary.ByKey != nil {
		out.ByKey = make(map[string]KeySummary, len(summary.ByKey))
		for key, value := range summary.ByKey {
			out.ByKey[key] = value
		}
	}
	return &out
}

func validateIdentity(userID, month string) error {
	if !validUserID(userID) {
		return fmt.Errorf("invalid usage archive user id")
	}
	if month != "" && !validMonth(month) {
		return fmt.Errorf("invalid usage archive month")
	}
	return nil
}
