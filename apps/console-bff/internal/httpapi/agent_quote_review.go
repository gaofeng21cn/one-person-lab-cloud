package httpapi

import (
	"encoding/json"
	"html/template"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Presentation fields are read from Catalog's existing public Quote, not stored
// as a second quote or approval. The full owner JSON stays in the MCP read.
type quoteReview struct {
	ID                   string `json:"id"`
	Purpose              string `json:"purpose"`
	Status               string `json:"status"`
	ExpiresAt            string `json:"expiresAt"`
	RuntimeVersionID     string `json:"runtimeVersionId"`
	CapabilityVersionID  string `json:"capabilityVersionId"`
	ComputePlanID        string `json:"computePlanId"`
	StoragePlanID        string `json:"storagePlanId"`
	PeriodStart          string `json:"periodStart"`
	PeriodEnd            string `json:"periodEnd"`
	TotalUSDMicros       string `json:"totalUSDMicros"`
	RefundTerms          string `json:"refundTerms"`
	RetentionTerms       string `json:"retentionTerms"`
	ExpectedInterruption string `json:"expectedInterruption"`
	ModelSelections      []struct {
		Slot    string `json:"slot"`
		ModelID string `json:"modelId"`
	} `json:"modelSelections"`
	LineItems []struct {
		Description     string      `json:"description"`
		Quantity        json.Number `json:"quantity"`
		AmountUSDMicros string      `json:"amountUSDMicros"`
	} `json:"lineItems"`
}

func quoteReviewStatus(quote quoteReview, now time.Time) string {
	expires, err := time.Parse(time.RFC3339Nano, quote.ExpiresAt)
	if err != nil {
		return "unknown"
	}
	if quote.Status == "offered" && !now.Before(expires) {
		return "expired"
	}
	switch quote.Status {
	case "offered", "accepted", "expired":
		return quote.Status
	}
	return "unknown"
}

func quoteUSD(micros string) string {
	n, ok := new(big.Int).SetString(micros, 10)
	if !ok || n.Sign() < 0 {
		return "金额暂不可用"
	}
	whole, fraction := new(big.Int), new(big.Int)
	whole.QuoRem(n, big.NewInt(1_000_000), fraction)
	decimal := fraction.String()
	decimal = strings.Repeat("0", 6-len(decimal)) + decimal
	decimal = strings.TrimRight(decimal, "0")
	if decimal == "" {
		decimal = "00"
	} else if len(decimal) == 1 {
		decimal += "0"
	}
	return "$" + whole.String() + "." + decimal
}

var quoteReviewPage = template.Must(template.New("quote-review").Funcs(template.FuncMap{"usd": quoteUSD}).Parse(`<!doctype html>
<html lang="zh-CN"{{if .Theme}} data-theme="{{.Theme}}"{{end}}><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="color-scheme" content="{{if .Theme}}{{.Theme}}{{else}}light dark{{end}}"><link rel="icon" type="image/webp" href="/opl-app-icon.webp"><link rel="apple-touch-icon" sizes="180x180" href="/apple-touch-icon.png"><title>报价审阅 · Cloud · One Person Lab</title>
<style>
:root{--bg:#f6f7f9;--surface:#ffffff;--line:#e2e5ea;--ink:#111318;--muted:#5b6270;--accent:#0369a1;--status-bg:#f0f9ff;--status-border:#bae6fd;--status-ink:#0c4a6e}
@media(prefers-color-scheme:dark){:root:not([data-theme="light"]){--bg:#0c0d10;--surface:#13151a;--line:#232730;--ink:#f1f3f7;--muted:#949cab;--accent:#38bdf8;--status-bg:#0c253c;--status-border:#0369a1;--status-ink:#e0f2fe}}
:root[data-theme="dark"]{--bg:#0c0d10;--surface:#13151a;--line:#232730;--ink:#f1f3f7;--muted:#949cab;--accent:#38bdf8;--status-bg:#0c253c;--status-border:#0369a1;--status-ink:#e0f2fe}
body{font:15px/1.6 -apple-system,BlinkMacSystemFont,"PingFang SC",system-ui,sans-serif;color:var(--ink);background:var(--bg);margin:0}
header{border-bottom:1px solid var(--line);background:var(--surface)}
.topbar{max-width:860px;margin:0 auto;padding:12px 24px;display:flex;align-items:center;justify-content:space-between;gap:16px}
.brand{display:inline-flex;align-items:center;gap:9px;text-decoration:none;color:var(--ink);font-weight:600;font-size:14.5px}
.brand-sep,.brand-sub{color:var(--muted);font-weight:500}
.brand-icon-dark{display:none}
@media(prefers-color-scheme:dark){:root:not([data-theme="light"]) .brand-icon-light{display:none}:root:not([data-theme="light"]) .brand-icon-dark{display:block}}
:root[data-theme="dark"] .brand-icon-light{display:none}:root[data-theme="dark"] .brand-icon-dark{display:block}
.wrap{padding:28px 24px 48px}
main{max-width:820px;margin:auto;background:var(--surface);border:1px solid var(--line);padding:32px;border-radius:16px}
h1{font-size:26px;margin:0 0 14px}h2{font-size:17px;margin-top:28px}
dl{display:grid;grid-template-columns:150px 1fr;gap:12px}dt{color:var(--muted)}dd{margin:0;overflow-wrap:anywhere}
table{width:100%;border-collapse:collapse}td,th{padding:12px;text-align:left;border-bottom:1px solid var(--line)}th{color:var(--muted);font-weight:600}
.total{font-size:30px;font-weight:700;margin:14px 0}
.status{padding:12px 14px;background:var(--status-bg);border:1px solid var(--status-border);color:var(--status-ink);border-radius:10px}
a{color:var(--accent);text-decoration:none}a:hover{text-decoration:underline}code{overflow-wrap:anywhere}
footer{margin-top:28px;padding-top:16px;border-top:1px solid var(--line);font-size:13.5px;color:var(--muted)}
@media(max-width:520px){.topbar{padding:10px 16px}.wrap{padding:16px 12px 32px}main{padding:20px}dl{grid-template-columns:1fr;gap:6px}dd{margin-bottom:10px}}
</style></head>
<body>
<header><div class="topbar"><a class="brand" href="/console/workspaces"><img class="brand-icon-light" src="/opl-app-icon.webp" width="24" height="24" alt=""><img class="brand-icon-dark" src="/opl-app-icon-dark.webp" width="24" height="24" alt=""><span>One Person Lab</span><span class="brand-sep">/</span><span class="brand-sub">Cloud</span></a><a href="/console/workspaces">← 打开 Console</a></div></header>
<div class="wrap"><main><h1>报价审阅</h1><p class="status">{{.StatusLabel}}</p><p class="total">{{usd .Quote.TotalUSDMicros}}</p>
<dl><dt>报价编号</dt><dd>{{.Quote.ID}}</dd><dt>用途</dt><dd>{{.Quote.Purpose}}</dd><dt>应用版本</dt><dd>{{if .Quote.RuntimeVersionID}}{{.Quote.RuntimeVersionID}}{{else}}{{.Quote.CapabilityVersionID}}{{end}}</dd><dt>计算套餐</dt><dd>{{.Quote.ComputePlanID}}</dd><dt>存储套餐</dt><dd>{{.Quote.StoragePlanID}}</dd><dt>模型</dt><dd>{{range .Quote.ModelSelections}}{{.Slot}}：{{.ModelID}}<br>{{else}}应用内置配置{{end}}</dd><dt>计费周期</dt><dd>{{.Quote.PeriodStart}} 至 {{.Quote.PeriodEnd}}</dd><dt>报价有效至</dt><dd>{{.Quote.ExpiresAt}}</dd></dl>
<h2>费用明细</h2><table><thead><tr><th>项目</th><th>数量</th><th>金额（美元）</th></tr></thead><tbody>{{range .Quote.LineItems}}<tr><td>{{.Description}}</td><td>{{.Quantity}}</td><td>{{usd .AmountUSDMicros}}</td></tr>{{end}}</tbody></table>
<h2>退款与数据保留</h2><p>{{.Quote.RefundTerms}}</p><p>{{.Quote.RetentionTerms}}</p>{{if .Quote.ExpectedInterruption}}<p>{{.Quote.ExpectedInterruption}}</p>{{end}}
<p>本页用于核对原报价。需要开通或调整时，请进入 Console 的 Workspace 流程完成确认。</p><a href="/console/workspaces">打开 Console</a>
<footer>读取时间：{{.Read.ObservedAt}}<br>版本：<code>{{.Read.Revision}}</code></footer></main></div></body></html>`))

func serveQuoteReview(routes http.Handler, w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self'; frame-ancestors 'self'; base-uri 'none'; form-action 'none'")
	expected := r.URL.Query().Get("revision")
	if expected == "" {
		writePublisherError(w, r, 400, "revision_required", "open the review path from a fresh Cloud quote read")
		return
	}
	read, code := readAgentOwner(routes, r, "/api/v2/quotes/"+url.PathEscape(r.PathValue("quoteId")))
	if code != http.StatusOK {
		writePublisherError(w, r, code, "quote_read_unavailable", "the original quote could not be read under the current session")
		return
	}
	if read.Revision != expected {
		writePublisherError(w, r, 409, "stale_revision", "the quote changed; read the original quote again before review")
		return
	}
	var quote quoteReview
	if json.Unmarshal(read.Data, &quote) != nil || quote.ID != r.PathValue("quoteId") {
		writePublisherError(w, r, 502, "invalid_quote_readback", "the original quote could not be verified")
		return
	}
	labels := map[string]string{"offered": "报价仍在有效期内；请核对以下金额与条款。", "accepted": "原报价已接受；请回读原 Workspace 操作查看进展。", "expired": "原报价已过期；需要新报价后再作决定。", "unknown": "报价有效状态暂不可用；请从原来源重新读取。"}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = quoteReviewPage.Execute(w, struct {
		Quote       quoteReview
		Read        agentRead
		StatusLabel string
		Theme       string
	}{quote, read, labels[quoteReviewStatus(quote, time.Now())], resolveSSRThemeAttr(r)})
}
