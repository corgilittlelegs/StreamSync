const STORAGE_THEME = "streamsync_theme";
const STORAGE_PAT = "streamsync_pat";
const STORAGE_REPO = "streamsync_repo";
const STORAGE_BRANCH = "streamsync_branch";
const PAGE_RENDER_CAP = 250;

const appState = {
  channels: [],
  status: null,
  sourcesCfg: null,
  sourcesDirty: false,
  tab: "channels",
  search: "",
  lang: "All",
  category: "All",
  reason: "All",
  showAll: false,
};

function el(tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined && text !== null) node.textContent = String(text);
  return node;
}

function isSafeHTTPS(url) {
  try {
    const u = new URL(url);
    return u.protocol === "https:";
  } catch {
    return false;
  }
}

function isAllowedSourceURL(raw) {
  const trimmed = raw.trim();
  if (!trimmed || /[\r\n\x00]/.test(trimmed)) return false;
  if (trimmed.toLowerCase().startsWith("local://")) {
    return !trimmed.includes("..") && trimmed.length > 8;
  }
  try {
    const u = new URL(trimmed);
    return (u.protocol === "https:" || u.protocol === "http:") && Boolean(u.hostname);
  } catch {
    return false;
  }
}

function initials(name) {
  const parts = String(name || "?").trim().split(/\s+/).slice(0, 2);
  return parts.map(p => p[0] || "").join("").toUpperCase() || "?";
}

function formatRelative(iso) {
  if (!iso) return "unknown";
  const diffSec = Math.max(0, Math.floor((Date.now() - new Date(iso).getTime()) / 1000));
  if (diffSec < 60) return `${diffSec}s ago`;
  if (diffSec < 3600) return `${Math.floor(diffSec / 60)}m ago`;
  if (diffSec < 86400) return `${Math.floor(diffSec / 3600)}h ago`;
  return `${Math.floor(diffSec / 86400)}d ago`;
}

function showToast(msg) {
  const toast = document.getElementById("toast");
  toast.textContent = msg;
  toast.classList.remove("hidden");
  clearTimeout(showToast._timer);
  showToast._timer = setTimeout(() => toast.classList.add("hidden"), 2600);
}

function initTheme() {
  const saved = localStorage.getItem(STORAGE_THEME);
  const preferred = saved || (window.matchMedia("(prefers-color-scheme: light)").matches ? "light" : "dark");
  applyTheme(preferred);

  document.getElementById("theme-toggle-btn").addEventListener("click", () => {
    const current = document.documentElement.getAttribute("data-theme") || "dark";
    const next = current === "dark" ? "light" : "dark";
    localStorage.setItem(STORAGE_THEME, next);
    applyTheme(next);
  });
}

function applyTheme(theme) {
  const safeTheme = theme === "light" ? "light" : "dark";
  document.documentElement.setAttribute("data-theme", safeTheme);
  document.getElementById("theme-toggle-btn").textContent = safeTheme === "dark" ? "Light" : "Dark";
}

function detectRepoSlug() {
  const saved = localStorage.getItem(STORAGE_REPO);
  if (saved) return saved;
  const host = window.location.hostname;
  if (host.endsWith(".github.io")) {
    const owner = host.slice(0, -".github.io".length);
    const seg = window.location.pathname.split("/").filter(Boolean)[0];
    if (owner && seg) return `${owner}/${seg}`;
  }
  return "";
}

function getPlaylistPublicURL() {
  return new URL("playlist.m3u", window.location.href).href;
}

function getPAT() {
  return localStorage.getItem(STORAGE_PAT) || "";
}

function updateTokenUI() {
  const unlocked = Boolean(getPAT());
  const badge = document.getElementById("token-badge");
  const clearBtn = document.getElementById("clear-token-btn");
  const commitBtn = document.getElementById("commit-sources-btn");

  badge.textContent = unlocked ? "Unlocked (this browser)" : "Read-only";
  badge.className = unlocked ? "badge badge-ok" : "badge";
  clearBtn.classList.toggle("hidden", !unlocked);
  commitBtn.disabled = !unlocked;
}

async function loadData() {
  const [plRes, stRes, srcRes] = await Promise.allSettled([
    fetch("data/playlist.json", { cache: "no-store" }),
    fetch("data/status.json", { cache: "no-store" }),
    fetch("config/sources.json", { cache: "no-store" }),
  ]);

  if (plRes.status === "fulfilled" && plRes.value.ok) {
    appState.channels = await plRes.value.json();
  }
  if (stRes.status === "fulfilled" && stRes.value.ok) {
    appState.status = await stRes.value.json();
  }
  if (srcRes.status === "fulfilled" && srcRes.value.ok) {
    appState.sourcesCfg = await srcRes.value.json();
  }

  renderHeader();
  renderStats();
  renderFilterOptions();
  renderChannels();
  renderDiagnostics();
  renderSources();
}

function renderHeader() {
  const urlEl = document.getElementById("playlist-url");
  urlEl.textContent = getPlaylistPublicURL();

  const st = appState.status;
  const metaEl = document.getElementById("sync-meta");
  const sanityEl = document.getElementById("sanity-badge");
  const dotEl = document.getElementById("health-dot");

  if (!st) {
    metaEl.textContent = "Run iptv-sync to generate playlist diagnostics.";
    return;
  }

  const langs = Object.keys(st.language_counts || {}).join(" & ") || "Configured sources";
  metaEl.textContent = `Last verified ${formatRelative(st.updated_at)} · Checked ${st.total_candidates} streams in ${(st.duration_ms / 1000).toFixed(1)}s · ${langs}`;

  if (st.sanity_warning) {
    sanityEl.classList.remove("hidden");
    sanityEl.title = st.sanity_warning;
    dotEl.className = "dot dot-warn";
  } else {
    sanityEl.classList.add("hidden");
    dotEl.className = "dot dot-ok";
  }

  document.getElementById("tab-count-channels").textContent = String(appState.channels.length);
  document.getElementById("tab-count-diagnostics").textContent = String((st.diagnostics || []).length);
  document.getElementById("tab-count-sources").textContent = String((appState.sourcesCfg?.sources || []).length);
}

function renderStats() {
  const st = appState.status;
  if (!st) return;

  document.getElementById("stat-working").textContent = String(st.working_count);
  const pct = st.total_candidates > 0 ? Math.round((st.working_count / st.total_candidates) * 100) : 0;
  document.getElementById("stat-rate").textContent = `${pct}%`;

  const langParts = Object.entries(st.language_counts || {}).map(([k, v]) => `${k}: ${v}`);
  document.getElementById("stat-langs").textContent = langParts.length ? langParts.join(" · ") : "—";
  document.getElementById("stat-grace").textContent = String(st.grace_count);
  document.getElementById("stat-failed").textContent = String(st.failed_count);
  document.getElementById("stat-geo").textContent = st.geo_blocked_count > 0 ? `${st.geo_blocked_count} geo` : "0 geo";
}

function renderFilterOptions() {
  const langs = ["All", ...new Set(appState.channels.map(c => c.language).filter(Boolean))];
  const pillsWrap = document.getElementById("lang-pills");
  pillsWrap.replaceChildren();

  langs.forEach(lang => {
    const btn = el("button", `pill-btn${appState.lang === lang ? " active" : ""}`, lang);
    btn.type = "button";
    btn.addEventListener("click", () => {
      appState.lang = lang;
      appState.showAll = false;
      renderFilterOptions();
      renderChannels();
    });
    pillsWrap.appendChild(btn);
  });

  const cats = ["All", ...new Set(appState.channels.map(c => c.category).filter(Boolean))].sort((a, b) => {
    if (a === "All") return -1;
    if (b === "All") return 1;
    return a.localeCompare(b);
  });
  const sel = document.getElementById("category-filter");
  const prevCat = appState.category;
  sel.replaceChildren();
  cats.forEach(cat => {
    const opt = el("option", "", cat === "All" ? "All Categories" : cat);
    opt.value = cat;
    sel.appendChild(opt);
  });
  sel.value = cats.includes(prevCat) ? prevCat : "All";
  appState.category = sel.value;
}

function renderChannels() {
  const q = appState.search.trim().toLowerCase();
  const filtered = appState.channels.filter(c => {
    if (appState.lang !== "All" && c.language !== appState.lang) return false;
    if (appState.category !== "All" && c.category !== appState.category) return false;
    if (q && !(`${c.name} ${c.group} ${c.category}`.toLowerCase().includes(q))) return false;
    return true;
  });

  const tbody = document.getElementById("channels-tbody");
  tbody.replaceChildren();

  const moreWrap = document.getElementById("channels-more-wrap");
  if (!filtered.length) {
    moreWrap.classList.add("hidden");
    const tr = el("tr");
    const td = el("td", "empty-cell", "No matching channels.");
    td.colSpan = 4;
    tr.appendChild(td);
    tbody.appendChild(tr);
    return;
  }

  const limit = appState.showAll ? filtered.length : Math.min(filtered.length, PAGE_RENDER_CAP);
  const frag = document.createDocumentFragment();

  for (let i = 0; i < limit; i++) {
    const ch = filtered[i];
    const tr = el("tr");

    // Channel cell with lazy HTTPS logo + initials fallback.
    const tdName = el("td");
    const cellWrap = el("div", "ch-cell");
    const avatar = el("span", "ch-avatar");
    if (ch.logo && isSafeHTTPS(ch.logo)) {
      const img = document.createElement("img");
      img.src = ch.logo;
      img.alt = "";
      img.loading = "lazy";
      img.decoding = "async";
      img.referrerPolicy = "no-referrer";
      img.addEventListener("error", () => {
        avatar.textContent = initials(ch.name);
      });
      avatar.appendChild(img);
    } else {
      avatar.textContent = initials(ch.name);
    }
    const nameSpan = el("span", "ch-name", ch.name);
    cellWrap.append(avatar, nameSpan);
    tdName.appendChild(cellWrap);

    const tdGroup = el("td", "muted", ch.group);
    const streamLabel = [ch.resolution, ch.codec].filter(Boolean).join(" · ") || "Verified";
    const tdStream = el("td", "mono muted", streamLabel);

    const tdStatus = el("td", "align-right");
    const statusWrap = el("span", "status-pill");
    const dot = el("span", `dot ${ch.status === "grace" ? "dot-warn" : "dot-ok"}`);
    const stText = el("span", "", ch.status === "grace" ? "Grace" : "Live");
    statusWrap.append(dot, stText);
    tdStatus.appendChild(statusWrap);

    tr.append(tdName, tdGroup, tdStream, tdStatus);
    frag.appendChild(tr);
  }

  tbody.appendChild(frag);
  if (filtered.length > limit) {
    moreWrap.classList.remove("hidden");
    document.getElementById("show-all-channels-btn").textContent = `Show all ${filtered.length} channels`;
  } else {
    moreWrap.classList.add("hidden");
  }
}

function triggerDownload(filename, content, mimeType) {
  const blob = new Blob([content], { type: mimeType });
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  a.click();
  URL.revokeObjectURL(url);
}

function csvCell(value) {
  let str = String(value ?? "");
  if (/^[=+\-@\t\r]/.test(str)) {
    str = `'${str}`;
  }
  return `"${str.replace(/"/g, '""')}"`;
}

function getFilteredDiagnostics() {
  const diags = appState.status?.diagnostics || [];
  return diags.filter(d => appState.reason === "All" || d.reason === appState.reason);
}

function renderDiagnostics() {
  const st = appState.status;
  const diags = st?.diagnostics || [];

  const healthRow = document.getElementById("source-health-row");
  healthRow.replaceChildren();
  (st?.sources || []).forEach(src => {
    const label = `${src.label}: ${src.method} (${src.channel_count})`;
    const badge = el("span", `badge ${src.method === "failed" ? "badge-warn" : ""}`, label);
    if (src.detail) badge.title = src.detail;
    healthRow.appendChild(badge);
  });

  const reasonCounts = { All: diags.length };
  diags.forEach(d => {
    reasonCounts[d.reason] = (reasonCounts[d.reason] || 0) + 1;
  });

  const pillsWrap = document.getElementById("reason-pills");
  pillsWrap.replaceChildren();
  Object.entries(reasonCounts).forEach(([reason, count]) => {
    const btn = el("button", `pill-btn${appState.reason === reason ? " active" : ""}`, `${reason} (${count})`);
    btn.type = "button";
    btn.addEventListener("click", () => {
      appState.reason = reason;
      renderDiagnostics();
    });
    pillsWrap.appendChild(btn);
  });

  const tbody = document.getElementById("diagnostics-tbody");
  tbody.replaceChildren();

  const rows = getFilteredDiagnostics();
  if (!rows.length) {
    const tr = el("tr");
    const td = el("td", "empty-cell", "No failed streams in this filter.");
    td.colSpan = 4;
    tr.appendChild(td);
    tbody.appendChild(tr);
    return;
  }

  const frag = document.createDocumentFragment();
  rows.forEach(d => {
    const tr = el("tr");
    tr.appendChild(el("td", "", d.name));
    tr.appendChild(el("td", "muted", d.language || d.group));
    const detailText = d.detail ? `${d.reason}: ${d.detail}` : d.reason;
    tr.appendChild(el("td", d.reason === "geo_blocked" ? "warn-text" : "err-text", detailText));
    tr.appendChild(el("td", "align-right mono muted", `${d.fail_count}x`));
    frag.appendChild(tr);
  });
  tbody.appendChild(frag);
}

function renderSources() {
  const list = document.getElementById("sources-list");
  list.replaceChildren();
  const sources = appState.sourcesCfg?.sources || [];

  document.getElementById("tab-count-sources").textContent = String(sources.length);

  if (!sources.length) {
    list.appendChild(el("div", "card muted", "No playlist sources configured."));
    return;
  }

  sources.sort((a, b) => (a.priority ?? 999) - (b.priority ?? 999));

  sources.forEach((src, idx) => {
    const item = el("div", "source-item");
    const meta = el("div", "source-meta");
    meta.appendChild(el("div", "source-title", `#${idx + 1} ${src.label} (${src.id})`));
    meta.appendChild(el("div", "source-url mono muted", (src.urls || [])[0] || "API-only"));

    const actions = el("div", "row-gap");

    const upBtn = el("button", "btn btn-secondary", "Up");
    upBtn.type = "button";
    upBtn.disabled = idx === 0;
    upBtn.addEventListener("click", () => moveSource(idx, -1));

    const downBtn = el("button", "btn btn-secondary", "Down");
    downBtn.type = "button";
    downBtn.disabled = idx === sources.length - 1;
    downBtn.addEventListener("click", () => moveSource(idx, 1));

    const toggleBtn = el("button", `btn btn-secondary ${src.enabled ? "ok-text" : "muted"}`, src.enabled ? "Enabled" : "Paused");
    toggleBtn.type = "button";
    toggleBtn.addEventListener("click", () => {
      src.enabled = !src.enabled;
      appState.sourcesDirty = true;
      renderSources();
    });

    const delBtn = el("button", "btn btn-secondary err-text", "Remove");
    delBtn.type = "button";
    delBtn.addEventListener("click", () => {
      appState.sourcesCfg.sources.splice(idx, 1);
      normalizePriorities();
      appState.sourcesDirty = true;
      renderSources();
    });

    actions.append(upBtn, downBtn, toggleBtn, delBtn);
    item.append(meta, actions);
    list.appendChild(item);
  });
}

function normalizePriorities() {
  (appState.sourcesCfg?.sources || []).forEach((s, idx) => {
    s.priority = idx + 1;
  });
}

function moveSource(idx, delta) {
  const arr = appState.sourcesCfg?.sources || [];
  const target = idx + delta;
  if (target < 0 || target >= arr.length) return;
  [arr[idx], arr[target]] = [arr[target], arr[idx]];
  normalizePriorities();
  appState.sourcesDirty = true;
  renderSources();
}

function switchTab(tab) {
  appState.tab = tab;
  document.querySelectorAll(".tab-btn").forEach(btn => {
    const active = btn.dataset.tab === tab;
    btn.classList.toggle("active", active);
    btn.setAttribute("aria-selected", String(active));
  });
  ["channels", "diagnostics", "sources"].forEach(id => {
    document.getElementById(`tab-${id}`).classList.toggle("hidden", id !== tab);
  });
}

function bindEvents() {
  document.querySelectorAll(".tab-btn").forEach(btn => {
    btn.addEventListener("click", () => switchTab(btn.dataset.tab));
  });

  document.getElementById("channel-search").addEventListener("input", e => {
    appState.search = e.target.value;
    appState.showAll = false;
    renderChannels();
  });

  document.getElementById("category-filter").addEventListener("change", e => {
    appState.category = e.target.value;
    appState.showAll = false;
    renderChannels();
  });

  document.getElementById("show-all-channels-btn").addEventListener("click", () => {
    appState.showAll = true;
    renderChannels();
  });

  document.getElementById("copy-url-btn").addEventListener("click", async () => {
    try {
      await navigator.clipboard.writeText(getPlaylistPublicURL());
      showToast("Copied permanent playlist.m3u URL");
    } catch {
      showToast("Copy failed — copy the link shown in the header");
    }
  });

  document.getElementById("sync-now-btn").addEventListener("click", async () => {
    const pat = getPAT();
    const slug = detectRepoSlug();
    if (!pat || !slug) {
      if (slug) {
        window.open(`https://github.com/${slug}/actions`, "_blank", "noopener,noreferrer");
      } else {
        showToast("Open Manage Sources to connect your repo token first");
      }
      return;
    }
    await triggerWorkflow(slug, pat);
  });

  document.getElementById("toggle-token-btn").addEventListener("click", () => {
    const panel = document.getElementById("token-panel");
    panel.classList.toggle("hidden");
    const slugInput = document.getElementById("repo-slug-input");
    if (!slugInput.value) slugInput.value = detectRepoSlug();
    const branchInput = document.getElementById("repo-branch-input");
    branchInput.value = localStorage.getItem(STORAGE_BRANCH) || "main";
  });

  document.getElementById("save-pat-btn").addEventListener("click", () => {
    const slug = document.getElementById("repo-slug-input").value.trim();
    const branch = document.getElementById("repo-branch-input").value.trim() || "main";
    const pat = document.getElementById("pat-input").value.trim();
    if (!/^[\w.-]+\/[\w.-]+$/.test(slug)) {
      showToast("Enter repo as owner/repo");
      return;
    }
    if (!pat) {
      showToast("Paste your Fine-Grained GitHub PAT");
      return;
    }
    localStorage.setItem(STORAGE_REPO, slug);
    localStorage.setItem(STORAGE_BRANCH, branch);
    localStorage.setItem(STORAGE_PAT, pat);
    document.getElementById("pat-input").value = "";
    document.getElementById("token-panel").classList.add("hidden");
    updateTokenUI();
    showToast("Token saved to this browser");
  });

  document.getElementById("clear-token-btn").addEventListener("click", () => {
    localStorage.removeItem(STORAGE_PAT);
    updateTokenUI();
    showToast("Token cleared from browser");
  });

  document.getElementById("add-source-form").addEventListener("submit", e => {
    e.preventDefault();
    const label = document.getElementById("new-label").value.trim();
    const url = document.getElementById("new-url").value.trim();
    const fallback = document.getElementById("new-fallback-url").value.trim();
    const excludeNot247 = document.getElementById("new-exclude-not247").checked;

    if (!label) {
      showToast("Enter a language or playlist label");
      return;
    }
    if (!isAllowedSourceURL(url)) {
      showToast("Primary URL must use http(s):// or local://");
      return;
    }
    if (fallback && !isAllowedSourceURL(fallback)) {
      showToast("Fallback URL must use http(s):// or local://");
      return;
    }

    if (!appState.sourcesCfg) {
      appState.sourcesCfg = { version: 1, epg_urls: [], blocklist_urls: [], sources: [] };
    }

    const baseID = label.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "") || "playlist";
    let id = baseID;
    let n = 2;
    const existingIDs = new Set(appState.sourcesCfg.sources.map(s => s.id));
    while (existingIDs.has(id)) {
      id = `${baseID}-${n++}`;
    }

    const urls = [url];
    if (fallback) urls.push(fallback);

    appState.sourcesCfg.sources.push({
      id,
      label,
      enabled: true,
      priority: appState.sourcesCfg.sources.length + 1,
      type: url.toLowerCase().startsWith("local://") ? "local" : "m3u",
      urls,
      exclude_tags: excludeNot247 ? ["[Not 24/7]"] : [],
      category_map: { default: "General" },
    });

    appState.sourcesDirty = true;
    e.target.reset();
    document.getElementById("new-exclude-not247").checked = true;
    renderSources();
    showToast(getPAT() ? `Added "${label}" — click Save & Sync to commit` : `Added "${label}" to local list`);
  });

  document.getElementById("download-json-btn").addEventListener("click", () => {
    if (!appState.sourcesCfg) return;
    triggerDownload("sources.json", JSON.stringify(appState.sourcesCfg, null, 2) + "\n", "application/json");
    showToast("Downloaded sources.json");
  });

  document.getElementById("export-diag-csv-btn").addEventListener("click", () => {
    const rows = getFilteredDiagnostics();
    if (!rows.length) {
      showToast("No diagnostics entries to export");
      return;
    }
    const header = ["Channel", "Language", "Group", "Reason", "Detail", "Consecutive Fails"].map(csvCell).join(",");
    const lines = rows.map(d =>
      [d.name, d.language, d.group, d.reason, d.detail, d.fail_count].map(csvCell).join(",")
    );
    const stamp = (appState.status?.updated_at || new Date().toISOString()).slice(0, 10);
    triggerDownload(`streamsync-diagnostics-${stamp}.csv`, [header, ...lines].join("\n") + "\n", "text/csv;charset=utf-8");
    showToast(`Exported ${rows.length} diagnostics rows (CSV)`);
  });

  document.getElementById("export-diag-json-btn").addEventListener("click", () => {
    if (!appState.status) {
      showToast("No diagnostics data loaded");
      return;
    }
    const payload = {
      ...appState.status,
      active_filter: appState.reason,
      diagnostics: getFilteredDiagnostics(),
    };
    const stamp = (appState.status.updated_at || new Date().toISOString()).slice(0, 10);
    triggerDownload(`streamsync-diagnostics-${stamp}.json`, JSON.stringify(payload, null, 2) + "\n", "application/json");
    showToast("Exported diagnostics report (JSON)");
  });

  document.getElementById("commit-sources-btn").addEventListener("click", commitSourcesToGitHub);
}

function encodeBase64UTF8(str) {
  const bytes = new TextEncoder().encode(str);
  let bin = "";
  for (const b of bytes) {
    bin += String.fromCharCode(b);
  }
  return btoa(bin);
}

async function commitSourcesToGitHub() {
  const pat = getPAT();
  const slug = detectRepoSlug();
  const branch = localStorage.getItem(STORAGE_BRANCH) || "main";
  if (!pat || !/^[\w.-]+\/[\w.-]+$/.test(slug)) {
    showToast("Connect your GitHub token & owner/repo first");
    return;
  }
  if (!appState.sourcesCfg?.sources?.length) {
    showToast("Cannot save an empty sources list");
    return;
  }

  const btn = document.getElementById("commit-sources-btn");
  btn.disabled = true;
  try {
    const apiBase = `https://api.github.com/repos/${slug}/contents/config/sources.json`;
    const headers = {
      Authorization: `Bearer ${pat}`,
      Accept: "application/vnd.github+json",
      "X-GitHub-Api-Version": "2022-11-28",
    };

    const getRes = await fetch(`${apiBase}?ref=${encodeURIComponent(branch)}`, { headers });
    if (!getRes.ok) {
      throw new Error(`GitHub read failed (${getRes.status})`);
    }
    const current = await getRes.json();
    const contentText = JSON.stringify(appState.sourcesCfg, null, 2) + "\n";
    const encoded = encodeBase64UTF8(contentText);

    const putRes = await fetch(apiBase, {
      method: "PUT",
      headers: { ...headers, "Content-Type": "application/json" },
      body: JSON.stringify({
        message: "chore: update playlist sources via StreamSync dashboard",
        content: encoded,
        sha: current.sha,
        branch,
      }),
    });
    if (!putRes.ok) {
      throw new Error(`GitHub save failed (${putRes.status})`);
    }

    appState.sourcesDirty = false;
    showToast("Saved config/sources.json — GitHub Actions rebuild started");
  } catch (err) {
    showToast(err.message || "Failed to save to GitHub");
  } finally {
    btn.disabled = !getPAT();
  }
}

async function triggerWorkflow(slug, pat) {
  const branch = localStorage.getItem(STORAGE_BRANCH) || "main";
  try {
    const res = await fetch(`https://api.github.com/repos/${slug}/actions/workflows/sync.yml/dispatches`, {
      method: "POST",
      headers: {
        Authorization: `Bearer ${pat}`,
        Accept: "application/vnd.github+json",
        "Content-Type": "application/json",
        "X-GitHub-Api-Version": "2022-11-28",
      },
      body: JSON.stringify({ ref: branch }),
    });
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    showToast("Triggered GitHub Actions sync");
  } catch (err) {
    showToast(`Sync trigger failed (${err.message})`);
  }
}

initTheme();
updateTokenUI();
bindEvents();
loadData();
