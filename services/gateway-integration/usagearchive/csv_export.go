package usagearchive

import (
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
	"time"
)

const csvHeader = "时间,API 密钥,模型,输入 Token,输出 Token,缓存读取 Token,缓存写入 Token,实际费用 (USD),API 路径,首个 Token 延迟 (ms),总耗时 (ms),请求 ID"

var asiaShanghai = time.FixedZone("Asia/Shanghai", 8*60*60)

// ExportRow is the complete customer export projection. Internal account,
// upstream, group, pricing multiplier, total cost, network and agent fields have
// no representation here.
type ExportRow struct {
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
}

// CSVWriter emits the header and rows incrementally. Call WriteHeader before
// the first WriteRow and Flush after the final row.
type CSVWriter struct {
	writer *csv.Writer
	out    io.Writer
	header bool
}

func NewCSVWriter(w io.Writer) *CSVWriter {
	return &CSVWriter{writer: csv.NewWriter(w), out: w}
}

func (w *CSVWriter) WriteHeader() error {
	if w.header {
		return nil
	}
	if _, err := io.WriteString(w.out, "\xEF\xBB\xBF"); err != nil {
		return err
	}
	if err := w.writer.Write([]string{"时间", "API 密钥", "模型", "输入 Token", "输出 Token", "缓存读取 Token", "缓存写入 Token", "实际费用 (USD)", "API 路径", "首个 Token 延迟 (ms)", "总耗时 (ms)", "请求 ID"}); err != nil {
		return err
	}
	w.header = true
	return nil
}

func (w *CSVWriter) WriteRow(row ExportRow) error {
	if !w.header {
		if err := w.WriteHeader(); err != nil {
			return err
		}
	}
	key := row.APIKeyName
	if key == "" {
		if row.APIKeyID != "" && row.APIKeyID != "0" {
			key = "#" + row.APIKeyID
		} else {
			key = "未关联密钥"
		}
	}
	endpoint := row.InboundEndpoint
	if endpoint == "" {
		endpoint = "-"
	}
	first := "-"
	if row.FirstTokenMS != nil {
		first = strconv.FormatInt(*row.FirstTokenMS, 10)
	}
	duration := "-"
	if row.DurationMS != nil {
		duration = strconv.FormatInt(*row.DurationMS, 10)
	}
	cost := fmt.Sprintf("%d.%06d", row.ActualCostUSDMicros/1_000_000, row.ActualCostUSDMicros%1_000_000)
	if row.ActualCostUSDMicros < 0 {
		cost = fmt.Sprintf("-%d.%06d", (-row.ActualCostUSDMicros)/1_000_000, (-row.ActualCostUSDMicros)%1_000_000)
	}
	return w.writer.Write([]string{
		row.CreatedAt.In(asiaShanghai).Format("2006-01-02 15:04:05"),
		key, row.Model, strconv.FormatInt(row.InputTokens, 10), strconv.FormatInt(row.OutputTokens, 10),
		strconv.FormatInt(row.CacheReadTokens, 10), strconv.FormatInt(row.CacheCreationTokens, 10),
		cost, endpoint, first, duration, row.RequestID,
	})
}

func (w *CSVWriter) Flush() error {
	w.writer.Flush()
	return w.writer.Error()
}
