// ============================================================
// download-speedup — frontend logic
// No build step, no framework — talks to /api/* directly.
// ============================================================

const $ = (sel, root = document) => root.querySelector(sel);

const els = {
  form:        $("#generator"),
  input:       $("#url-input"),
  generateBtn: $("#generate-btn"),
  result:      $("#result"),
  resultURL:   $("#result-url"),
  resultHost:  $("#result-host"),
  resultOpen:  $("#result-open"),
  resultCurl:  $("#result-curl"),
  resultWget:  $("#result-wget"),
  copyBtn:     $("#copy-btn"),
  error:       $("#error"),
  domainList:  $("#domain-list"),
  statsGrid:   $("#stats-grid"),
  recentBody:  $("#recent-body"),
  footerVer:   $("#footer-version"),
};

const PUBLIC_BASE = window.location.origin;
const apiBaseSpans = document.querySelectorAll('[id^="api-base-"]');
apiBaseSpans.forEach(s => s.textContent = PUBLIC_BASE);

// ---------- helpers ----------
function setError(msg) {
  if (!msg) { els.error.hidden = true; els.error.textContent = ""; return; }
  els.error.hidden = false;
  els.error.textContent = msg;
}
function showResult({ accelerated_url, host }) {
  els.resultURL.textContent = accelerated_url;
  els.resultHost.textContent = host;
  els.resultOpen.href = accelerated_url;
  els.result.hidden = false;
  els.copyBtn.classList.remove("copied");
  els.copyBtn.querySelector("span").textContent = "Copy";
}
async function copyToClipboard(text) {
  if (navigator.clipboard?.writeText) {
    try { await navigator.clipboard.writeText(text); return true; } catch (_) {}
  }
  // Fallback for non-HTTPS / older browsers.
  const ta = document.createElement("textarea");
  ta.value = text; ta.style.position = "fixed"; ta.style.opacity = "0";
  document.body.appendChild(ta); ta.select();
  let ok = false; try { ok = document.execCommand("copy"); } catch (_) {}
  document.body.removeChild(ta);
  return ok;
}
function humanBytes(n) {
  if (!Number.isFinite(n) || n < 0) return "–";
  const units = ["B", "KiB", "MiB", "GiB", "TiB", "PiB"];
  let i = 0; while (n >= 1024 && i < units.length - 1) { n /= 1024; i++; }
  return `${n.toFixed(n < 10 && i > 0 ? 2 : 1)} ${units[i]}`;
}
function humanDuration(s) {
  if (!Number.isFinite(s) || s < 0) return "–";
  if (s < 60) return `${s | 0}s`;
  const m = Math.floor(s / 60), r = (s % 60) | 0;
  if (m < 60) return `${m}m ${r}s`;
  const h = Math.floor(m / 60), rm = m % 60;
  if (h < 24) return `${h}h ${rm}m`;
  const d = Math.floor(h / 24), rh = h % 24;
  return `${d}d ${rh}h`;
}
function statusClass(status) {
  if (status >= 200 && status < 300) return "status-ok";
  if (status >= 300 && status < 400) return "status-redir";
  return "status-err";
}
function timeAgo(ts) {
  const diff = (Date.now() - new Date(ts).getTime()) / 1000;
  if (diff < 60) return `${diff | 0}s ago`;
  if (diff < 3600) return `${(diff / 60) | 0}m ago`;
  if (diff < 86400) return `${(diff / 3600) | 0}h ago`;
  return new Date(ts).toLocaleString();
}

// ---------- generator ----------
els.form.addEventListener("submit", async (ev) => {
  ev.preventDefault();
  setError("");
  const raw = els.input.value.trim();
  if (!raw) { setError("Please paste a URL first."); return; }

  els.generateBtn.disabled = true;
  els.generateBtn.querySelector(".btn-label").textContent = "Generating…";
  try {
    const r = await fetch("/api/generate", {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ url: raw }),
    });
    if (!r.ok) throw new Error(`server returned HTTP ${r.status}`);
    const data = await r.json();
    if (!data.allowed) {
      setError(data.reason ? `Not allowed: ${data.reason}` : "URL is not allowed.");
      els.result.hidden = true;
      return;
    }
    showResult(data);
  } catch (err) {
    setError(err.message || "Generation failed.");
    els.result.hidden = true;
  } finally {
    els.generateBtn.disabled = false;
    els.generateBtn.querySelector(".btn-label").textContent = "Generate";
  }
});

els.copyBtn.addEventListener("click", async () => {
  const text = els.resultURL.textContent;
  if (!text) return;
  const ok = await copyToClipboard(text);
  if (ok) {
    els.copyBtn.classList.add("copied");
    els.copyBtn.querySelector("span").textContent = "Copied";
    setTimeout(() => {
      els.copyBtn.classList.remove("copied");
      els.copyBtn.querySelector("span").textContent = "Copy";
    }, 1600);
  }
});

function quoteShell(s) {
  // Single-quote then escape any embedded single quotes.
  return `'${s.replace(/'/g, "'\\''")}'`;
}

els.resultCurl.addEventListener("click", async () => {
  const url = els.resultURL.textContent;
  if (!url) return;
  const cmd = `curl -L -o file.bin ${quoteShell(url)}`;
  if (await copyToClipboard(cmd)) flashAction(els.resultCurl, "Copied curl ✓");
});
els.resultWget.addEventListener("click", async () => {
  const url = els.resultURL.textContent;
  if (!url) return;
  const cmd = `wget -c -O file.bin ${quoteShell(url)}`;
  if (await copyToClipboard(cmd)) flashAction(els.resultWget, "Copied wget ✓");
});
function flashAction(btn, msg) {
  const orig = btn.textContent;
  btn.textContent = msg;
  setTimeout(() => { btn.textContent = orig; }, 1600);
}

// Convenience: paste then auto-fill if URL is already in clipboard? Skipped —
// clipboard auto-reads need permission and surprise the user.

// Pre-fill from #u= hash, useful for sharing.
(function maybePrefillFromHash() {
  if (!location.hash.startsWith("#u=")) return;
  try {
    const raw = decodeURIComponent(location.hash.slice(3));
    if (raw) {
      els.input.value = raw;
      els.form.requestSubmit();
    }
  } catch (_) {}
})();

// ---------- config (allowed domains) ----------
async function loadConfig() {
  try {
    const r = await fetch("/api/config");
    const cfg = await r.json();
    renderDomains(cfg);
  } catch (_) {
    els.domainList.innerHTML = `<li class="muted">Could not load configuration.</li>`;
  }
}
function renderDomains(cfg) {
  els.domainList.innerHTML = "";
  if (cfg.domain_mode === "open") {
    const li = document.createElement("li");
    li.className = "open";
    li.textContent = "open mode — any host is accepted";
    els.domainList.appendChild(li);
    return;
  }
  const domains = cfg.allowed_domains || [];
  if (!domains.length) {
    els.domainList.innerHTML = `<li class="muted">No domains configured.</li>`;
    return;
  }
  for (const d of domains) {
    const li = document.createElement("li");
    li.textContent = d;
    els.domainList.appendChild(li);
  }
}

// ---------- stats ----------
async function loadStats() {
  try {
    const r = await fetch("/api/stats");
    const s = await r.json();
    setStat("uptime", humanDuration(s.uptime_seconds));
    setStat("active", String(s.active_downloads));
    setStat("total",  String(s.total_requests));
    setStat("bytes",  humanBytes(Number(s.bytes_transferred)));
    renderRecent(s.recent || []);
  } catch (_) { /* leave dashes */ }
}
function setStat(name, value) {
  const el = els.statsGrid.querySelector(`[data-stat="${name}"]`);
  if (el) el.textContent = value;
}
function renderRecent(items) {
  if (!items.length) {
    els.recentBody.innerHTML = `<tr><td colspan="5" class="muted">No requests yet.</td></tr>`;
    return;
  }
  const frag = document.createDocumentFragment();
  for (const it of items) {
    const tr = document.createElement("tr");
    const cells = [
      timeAgo(it.timestamp),
      it.host || "–",
      `<span class="${statusClass(it.status)}">${it.status || "—"}</span>`,
      humanBytes(it.bytes),
      humanDuration(it.duration_seconds),
    ];
    tr.innerHTML = `
      <td>${escapeHTML(cells[0])}</td>
      <td>${escapeHTML(cells[1])}</td>
      <td>${cells[2]}</td>
      <td class="num">${escapeHTML(cells[3])}</td>
      <td class="num">${escapeHTML(cells[4])}</td>
    `;
    frag.appendChild(tr);
  }
  els.recentBody.innerHTML = "";
  els.recentBody.appendChild(frag);
}
function escapeHTML(s) { return String(s).replace(/[&<>"']/g, c => ({"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;","'":"&#39;"}[c])); }
function escapeAttr(s) { return escapeHTML(s); }

// ---------- boot ----------
loadConfig();
loadStats();
setInterval(loadStats, 8000);
