package httpapi

import (
	"crypto/rand"
	"encoding/hex"
	"html/template"
	"net/http"
)

func resolveSSRThemeAttr(r *http.Request) string {
	if r == nil {
		return ""
	}
	c, err := r.Cookie("opl_theme")
	if err != nil || c == nil {
		return ""
	}
	if c.Value == "light" || c.Value == "dark" {
		return c.Value
	}
	return ""
}

func (s *Server) agentConnectionsPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	caller, err := RequireSession(r.Context(), s.identity, r)
	if err != nil {
		writePublisherIdentityError(w, r, err)
		return
	}
	var nonce [24]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		writePublisherError(w, r, 503, "page_unavailable", "connection page unavailable")
		return
	}
	value := hex.EncodeToString(nonce[:])
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-"+value+"'; style-src 'nonce-"+value+"'; img-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = agentConnectionsTemplate.Execute(w, struct{ Nonce, CSRF, Name, Theme string }{
		value,
		caller.Session.GetCsrfToken(),
		caller.Session.GetDisplayName(),
		resolveSSRThemeAttr(r),
	})
}

var agentConnectionsTemplate = template.Must(template.New("agent-connections").Parse(`<!doctype html>
<html lang="zh-CN"{{if .Theme}} data-theme="{{.Theme}}"{{end}}><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="color-scheme" content="{{if .Theme}}{{.Theme}}{{else}}light dark{{end}}"><link rel="icon" type="image/webp" href="/opl-app-icon.webp"><link rel="apple-touch-icon" sizes="180x180" href="/apple-touch-icon.png"><title>Agent 连接 · Cloud · One Person Lab</title>
<style nonce="{{.Nonce}}">
:root{--bg:#f6f7f9;--surface:#ffffff;--line:#e2e5ea;--ink:#111318;--muted:#5b6270;--accent:#0369a1;--accent-hover:#0284c7;--input-border:#c9cfd8}
@media(prefers-color-scheme:dark){:root:not([data-theme="light"]){--bg:#0c0d10;--surface:#13151a;--line:#232730;--ink:#f1f3f7;--muted:#949cab;--accent:#38bdf8;--accent-hover:#7dd3fc;--input-border:#323846}}
:root[data-theme="dark"]{--bg:#0c0d10;--surface:#13151a;--line:#232730;--ink:#f1f3f7;--muted:#949cab;--accent:#38bdf8;--accent-hover:#7dd3fc;--input-border:#323846}
body{margin:0;background:var(--bg);color:var(--ink);font:15px/1.6 -apple-system,BlinkMacSystemFont,"PingFang SC",system-ui,sans-serif}
header{border-bottom:1px solid var(--line);background:var(--surface)}
.topbar{max-width:780px;margin:0 auto;padding:12px 24px;display:flex;align-items:center;justify-content:space-between;gap:16px}
.brand{display:inline-flex;align-items:center;gap:9px;text-decoration:none;color:var(--ink);font-weight:600;font-size:14.5px}
.brand-sep,.brand-sub{color:var(--muted);font-weight:500}
.brand-icon-dark{display:none}
@media(prefers-color-scheme:dark){:root:not([data-theme="light"]) .brand-icon-light{display:none}:root:not([data-theme="light"]) .brand-icon-dark{display:block}}
:root[data-theme="dark"] .brand-icon-light{display:none}:root[data-theme="dark"] .brand-icon-dark{display:block}
main{max-width:780px;margin:36px auto 56px;padding:0 24px}h1{font-size:28px;line-height:1.25;margin:0 0 8px}h2{font-size:17px;margin:0 0 12px}
section{padding:24px;background:var(--surface);border:1px solid var(--line);border-radius:14px;margin:18px 0}
label{display:block;font-weight:600;font-size:14px}
input{box-sizing:border-box;width:100%;max-width:420px;padding:10px 12px;margin:8px 0 16px;border:1px solid var(--input-border);border-radius:8px;background:var(--bg);color:var(--ink);font:inherit}
button{background:var(--accent);color:#fff;border:0;padding:9px 16px;border-radius:8px;font:600 14px/1.3 inherit;cursor:pointer}
:root[data-theme="dark"] button{color:#08131f}
@media(prefers-color-scheme:dark){:root:not([data-theme="light"]) button{color:#08131f}}
button:disabled{opacity:.55;cursor:default}
li{padding:14px 0;border-bottom:1px solid var(--line);overflow-wrap:anywhere}li:last-child{border-bottom:0}li button{margin-top:8px}
ul{padding:0;margin:0;list-style:none}small{display:block;color:var(--muted)}a{color:var(--accent);text-decoration:none}a:hover{text-decoration:underline}code{overflow-wrap:anywhere}#status{min-height:1.6em;color:var(--muted)}
@media(max-width:480px){.topbar{padding:10px 16px}main{margin-top:24px;padding:0 16px}section{padding:18px}h1{font-size:24px}}
</style></head><body>
<header><div class="topbar"><a class="brand" href="/console/overview"><img class="brand-icon-light" src="/opl-app-icon.webp" width="24" height="24" alt=""><img class="brand-icon-dark" src="/opl-app-icon-dark.webp" width="24" height="24" alt=""><span>One Person Lab</span><span class="brand-sep">/</span><span class="brand-sub">Cloud</span></a><a href="/console/overview">← 返回控制台</a></div></header>
<main><h1>连接你的 Agent</h1><p>当前账号：{{.Name}}</p>
<p>让 Agent 读取当前账号的资源方案、工作区、报价及操作进度。授权最长一小时，退出当前 Cloud 会话后失效。</p>
<section><h2>下载连接凭证</h2><form id="issue"><label for="label">连接名称</label><input id="label" name="label" required maxlength="256" placeholder="例如：我的 Codex"><br><button id="download" type="submit">授权只读访问并下载</button></form>
<p>将下载的 JSON 文件交给 Cloud 连接工具导入。凭证只下载一次，请勿粘贴到聊天中。</p><p id="status" role="status" aria-live="polite"></p></section>
<section><h2>已授权连接</h2><p>撤销后，下一次调用即失效。</p><ul id="connections"></ul></section>
</main><script nonce="{{.Nonce}}">
const csrf = {{.CSRF}};
const status = document.getElementById('status');
const button = document.getElementById('download');
const label = document.getElementById('label');
label.addEventListener('input', () => label.setCustomValidity(Array.from(label.value.trim()).length > 128 ? '连接名称最多 128 个字符。' : ''));
async function metadata() {
  const response = await fetch('/api/v2/auth/agent-credentials', {credentials:'same-origin',cache:'no-store'});
  if (!response.ok) throw new Error('无法读取连接，请重新登录后再试。');
  const data = await response.json();
  const list = document.getElementById('connections'); list.replaceChildren();
  if (data.items.length === 0) { const item = document.createElement('li'); item.textContent = '暂无连接。'; list.append(item); }
  for (const entry of data.items) {
    const item = document.createElement('li'); const name = document.createElement('strong'); name.textContent = entry.label; item.append(name);
    const detail = document.createElement('small'); detail.textContent = entry.revokedAt ? '已撤销' : '到期时间：' + new Date(entry.expiresAt).toLocaleString(); item.append(detail);
    if (!entry.revokedAt && Date.parse(entry.expiresAt) > Date.now()) {
      const revoke = document.createElement('button'); revoke.type = 'button'; revoke.textContent = '撤销连接';
      revoke.addEventListener('click', async () => {
        revoke.disabled = true;
        try {
          const result = await fetch('/api/v2/auth/agent-credentials/' + encodeURIComponent(entry.id), {method:'DELETE',credentials:'same-origin',headers:{'X-CSRF-Token':csrf}});
          if (!result.ok) throw new Error('撤销未完成，请刷新连接状态后重试。');
          status.textContent = '连接已撤销。'; await metadata();
        } catch (error) { status.textContent = error.message; revoke.disabled = false; }
      }); item.append(revoke);
    } list.append(item);
  }
}
document.getElementById('issue').addEventListener('submit', async event => {
  event.preventDefault(); button.disabled = true; status.textContent = '';
  try {
    const response = await fetch('/api/v2/auth/agent-credentials', {method:'POST',credentials:'same-origin',cache:'no-store',headers:{'Content-Type':'application/json','X-CSRF-Token':csrf},body:JSON.stringify({label:document.getElementById('label').value})});
    if (!response.ok) throw new Error('授权未完成，请刷新连接状态并检查登录状态后再试。');
    const blob = await response.blob(); const url = URL.createObjectURL(blob);
    const link = document.createElement('a'); link.href = url; link.download = 'opl-cloud-credential.json'; link.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
    status.textContent = '凭证已下载。请通过 Cloud 连接工具导入；若未保存，可撤销后重新签发。'; await metadata();
  } catch (error) { status.textContent = error.message; }
  finally { button.disabled = false; }
});
metadata().catch(error => { status.textContent = error.message; });
</script></body></html>`))
