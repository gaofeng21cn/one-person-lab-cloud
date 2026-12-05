package usagearchive

import (
	"compress/gzip"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	userIDPattern = regexp.MustCompile(`^[0-9]+$`)
	monthPattern  = regexp.MustCompile(`^\d{4}-(0[1-9]|1[0-2])$`)
)

type FSStore struct {
	root   string
	prefix string
}

func NewFSStore(root, prefix string) (*FSStore, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil, fmt.Errorf("usage archive directory is required")
	}
	prefix = strings.Trim(strings.TrimSpace(prefix), "/")
	if prefix == "" {
		prefix = "v1"
	}
	return &FSStore{root: filepath.Clean(root), prefix: prefix}, nil
}

func validUserID(userID string) bool {
	return userIDPattern.MatchString(userID)
}

func validMonth(month string) bool {
	return monthPattern.MatchString(month)
}

func (s *FSStore) ListUserMonths(ctx context.Context, userID string) ([]string, error) {
	if err := validateIdentity(userID, ""); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}
	dir := filepath.Join(s.root, filepath.FromSlash(s.prefix), "users", userID)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	months := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, "summary-") || !strings.HasSuffix(name, ".json") {
			continue
		}
		month := strings.TrimSuffix(strings.TrimPrefix(name, "summary-"), ".json")
		if validMonth(month) {
			months = append(months, month)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(months)))
	return months, nil
}

func (s *FSStore) ReadUserMonthSummary(ctx context.Context, userID, month string) (*MonthSummary, error) {
	if err := validateIdentity(userID, month); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}
	path := filepath.Join(s.root, filepath.FromSlash(s.prefix), "users", userID, "summary-"+month+".json")
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var summary MonthSummary
	if err := json.Unmarshal(raw, &summary); err != nil {
		return nil, fmt.Errorf("decode usage archive summary: %w", err)
	}
	if summary.Month != "" && summary.Month != month || summary.UserID != "" && summary.UserID != userID {
		return nil, fmt.Errorf("usage archive summary identity mismatch")
	}
	if summary.ByKey == nil {
		summary.ByKey = map[string]KeySummary{}
	}
	return &summary, nil
}

func (s *FSStore) ReadUserMonthRecords(ctx context.Context, userID, month string) ([]Record, error) {
	records := make([]Record, 0)
	if err := s.StreamUserMonthRecords(ctx, userID, month, func(rec Record) error {
		records = append(records, rec)
		return nil
	}); err != nil {
		return nil, err
	}
	return normalizeRecords(records), nil
}

// StreamUserMonthRecords decodes gzipped archive CSV rows sequentially.
func (s *FSStore) StreamUserMonthRecords(ctx context.Context, userID, month string, emit func(Record) error) error {
	if err := validateIdentity(userID, month); err != nil {
		return err
	}
	path := filepath.Join(s.root, filepath.FromSlash(s.prefix), "users", userID, month+".csv.gz")
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		return fmt.Errorf("open usage archive gzip: %w", err)
	}
	defer gz.Close()
	return streamArchiveCSV(ctx, gz, emit)
}

func streamArchiveCSV(ctx context.Context, reader io.Reader, emit func(Record) error) error {
	csvReader := csv.NewReader(reader)
	csvReader.ReuseRecord = true
	header, err := csvReader.Read()
	if err != nil {
		return fmt.Errorf("read usage archive header: %w", err)
	}
	index := make(map[string]int, len(header))
	for i, column := range header {
		column = strings.TrimPrefix(column, "\uFEFF")
		index[column] = i
	}
	required := []string{"created_at", "api_key_id", "api_key_name", "model", "input_tokens", "output_tokens", "cache_read_tokens", "cache_creation_tokens", "actual_cost_usd_micros", "inbound_endpoint", "first_token_ms", "duration_ms", "request_id", "request_type"}
	for _, column := range required {
		if _, ok := index[column]; !ok {
			return fmt.Errorf("usage archive is missing %s", column)
		}
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		row, err := csvReader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read usage archive row: %w", err)
		}
		value := func(column string) string {
			i := index[column]
			if i >= len(row) {
				return ""
			}
			return strings.TrimSpace(row[i])
		}
		created, err := parseArchiveTime(value("created_at"))
		if err != nil {
			return err
		}
		input, err := parseNonNegativeInt(value("input_tokens"))
		if err != nil {
			return err
		}
		output, err := parseNonNegativeInt(value("output_tokens"))
		if err != nil {
			return err
		}
		cacheRead, err := parseNonNegativeInt(value("cache_read_tokens"))
		if err != nil {
			return err
		}
		cacheCreation, err := parseNonNegativeInt(value("cache_creation_tokens"))
		if err != nil {
			return err
		}
		cost, err := parseNonNegativeInt(value("actual_cost_usd_micros"))
		if err != nil {
			return err
		}
		first, err := parseOptionalNonNegativeInt(value("first_token_ms"))
		if err != nil {
			return err
		}
		duration, err := parseOptionalNonNegativeInt(value("duration_ms"))
		if err != nil {
			return err
		}
		if err := emit(Record{
			CreatedAt: created, APIKeyID: strings.Clone(value("api_key_id")), APIKeyName: strings.Clone(value("api_key_name")),
			Model: strings.Clone(value("model")), InputTokens: input, OutputTokens: output,
			CacheReadTokens: cacheRead, CacheCreationTokens: cacheCreation,
			ActualCostUSDMicros: cost, InboundEndpoint: strings.Clone(value("inbound_endpoint")),
			FirstTokenMS: first, DurationMS: duration, RequestID: strings.Clone(value("request_id")),
			RequestType: strings.Clone(value("request_type")),
		}); err != nil {
			return err
		}
	}
	return nil
}

func parseArchiveTime(raw string) (time.Time, error) {
	value := strings.TrimSpace(raw)
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid usage archive created_at")
}

func parseNonNegativeInt(raw string) (int64, error) {
	value, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || value < 0 {
		return 0, fmt.Errorf("invalid usage archive integer")
	}
	return value, nil
}

func parseOptionalNonNegativeInt(raw string) (*int64, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	value, err := parseNonNegativeInt(raw)
	if err != nil {
		return nil, err
	}
	return &value, nil
}
