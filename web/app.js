const STORAGE_THEME = "streamsync_theme";
const STORAGE_PAT = "streamsync_pat";
const STORAGE_REPO = "streamsync_repo";
const STORAGE_BRANCH = "streamsync_branch";
const STORAGE_CUSTOM_DRAFTS = "streamsync_custom_drafts";
const PAGE_RENDER_CAP = 180;
const CATALOG_RENDER_CAP = 80;
const CUSTOM_SLUG_RE = /^[a-z0-9][a-z0-9-]{0,47}$/;
const SVG_NS = "http://www.w3.org/2000/svg";

const appState = {
  channels: [],
  status: null,
  sourcesCfg: null,
  sourcesDirty: false,
  customCfg: { version: 1, playlists: [] },
  customStatus: null,
  customDirty: false,
  activeCustomID: null,
  catalog: [],
  countryNames: {},
  languageNames: {},
  catalogLoaded: false,
  catalogLoading: false,
  catalogError: "",
  catalogMeta: null,
  builderSearch: "",
  builderCountry: "All",
  builderLang: "All",
  builderCategory: "All",
  builderHideNot247: true,
  builderLimit: CATALOG_RENDER_CAP,
  builderMobileView: "catalog",
  tab: "channels",
  search: "",
  lang: "All",
  category: "All",
  showAll: false,
  expandedKey: null,
  diagOpen: { dead: true, geo: false, grace: false, epg: false },
  syncing: false,
};

function el(tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined && text !== null) node.textContent = String(text);
  return node;
}

function createChevronSVG() {
  const svg = document.createElementNS(SVG_NS, "svg");
  svg.setAttribute("class", "chevron");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("fill", "none");
  svg.setAttribute("stroke", "currentColor");
  svg.setAttribute("stroke-width", "2");
  svg.setAttribute("aria-hidden", "true");
  const poly = document.createElementNS(SVG_NS, "polyline");
  poly.setAttribute("points", "9 18 15 12 9 6");
  svg.appendChild(poly);
  return svg;
}

function isSafeHTTPS(raw) {
  try {
    return new URL(raw).protocol === "https:";
  } catch {
    return false;
  }
}

function isSafeHTTPorHTTPS(raw) {
  try {
    const u = new URL(raw);
    return (u.protocol === "https:" || u.protocol === "http:") && Boolean(u.hostname);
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
  return isSafeHTTPorHTTPS(trimmed);
}

function initials(name) {
  const parts = String(name || "?").trim().split(/\s+/).slice(0, 2);
  return parts.map(p => p[0] || "").join("").toUpperCase() || "?";
}

function cleanChannelName(name) {
  return String(name || "")
    .replace(/\s*\((?:\d{3,4}[pi]|4k|hd|sd|uhd|fhd)\)/gi, "")
    .replace(/\s*\[(?:geo-blocked|not 24\/7)\]/gi, "")
    .replace(/\s{2,}/g, " ")
    .trim() || String(name || "");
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
  showToast._timer = setTimeout(() => toast.classList.add("hidden"), 2500);
}

function initTheme() {
  const saved = localStorage.getItem(STORAGE_THEME);
  const preferred = saved || (window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light");
  applyTheme(preferred);

  document.getElementById("theme-toggle-btn").addEventListener("click", () => {
    const current = document.documentElement.getAttribute("data-theme") || "light";
    const next = current === "light" ? "dark" : "light";
    localStorage.setItem(STORAGE_THEME, next);
    applyTheme(next);
  });
}

function applyTheme(theme) {
  const safe = theme === "dark" ? "dark" : "light";
  document.documentElement.setAttribute("data-theme", safe);
  document.getElementById("theme-icon-moon").classList.toggle("hidden", safe === "dark");
  document.getElementById("theme-icon-sun").classList.toggle("hidden", safe === "light");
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
  const builderSaveBtn = document.getElementById("builder-save-sync-btn");
  const authNote = document.getElementById("builder-auth-note");

  badge.textContent = unlocked ? "Unlocked (this browser)" : "Read-only";
  badge.className = unlocked ? "pill pill-healthy" : "pill pill-dropped";
  clearBtn.classList.toggle("hidden", !unlocked);
  commitBtn.disabled = !unlocked;
  if (builderSaveBtn) builderSaveBtn.disabled = !unlocked;
  if (authNote) {
    authNote.textContent = unlocked
      ? "Token connected: Save & Sync commits config/custom-playlists.json to GitHub and validates only lists toggled Host on Pages. Note: public repos make committed lists visible in config/."
      : "Visitors can save drafts locally in this browser and download unverified .m3u files anytime. Connect your GitHub token in Sources to commit & verify hosted lists.";
  }
}

async function loadData() {
  const [plRes, stRes, srcRes, customCfgRes, customStRes] = await Promise.allSettled([
    fetch("data/playlist.json", { cache: "no-store" }),
    fetch("data/status.json", { cache: "no-store" }),
    fetch("config/sources.json", { cache: "no-store" }),
    fetch("config/custom-playlists.json", { cache: "no-store" }),
    fetch("data/custom-playlists.json", { cache: "no-store" }),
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
  if (customCfgRes.status === "fulfilled" && customCfgRes.value.ok) {
    const parsed = await customCfgRes.value.json();
    if (parsed && Array.isArray(parsed.playlists)) {
      appState.customCfg = parsed;
    }
  }
  if (customStRes.status === "fulfilled" && customStRes.value.ok) {
    appState.customStatus = await customStRes.value.json();
  }

  // Merge local visitor drafts if saved without a connected token and no unsaved edits exist.
  if (!getPAT()) {
    try {
      const localRaw = localStorage.getItem(STORAGE_CUSTOM_DRAFTS);
      if (localRaw) {
        const localParsed = JSON.parse(localRaw);
        if (localParsed && Array.isArray(localParsed.playlists) && localParsed.playlists.length > 0) {
          appState.customCfg = localParsed;
        }
      }
    } catch {
      // ignore corrupted local draft cache
    }
  }

  if (!appState.activeCustomID && appState.customCfg.playlists.length > 0) {
    appState.activeCustomID = appState.customCfg.playlists[0].id;
  }

  renderHeader();
  renderHealthCard();
  renderFilterOptions();
  renderChannels();
  renderDiagnostics();
  renderSources();
  renderBuilder();
}

function renderHeader() {
  document.getElementById("playlist-url").textContent = getPlaylistPublicURL();

  const st = appState.status;
  const metaEl = document.getElementById("sync-meta");
  const sanityEl = document.getElementById("sanity-badge");
  const dotEl = document.getElementById("health-dot");

  if (!st) {
    metaEl.textContent = "Run iptv-sync to generate playlist data.";
    return;
  }

  if (!appState.syncing) {
    metaEl.textContent = `Verified ${formatRelative(st.updated_at)} · ${st.total_candidates} streams · ${(st.duration_ms / 1000).toFixed(1)}s`;
  }

  if (st.sanity_warning) {
    sanityEl.classList.remove("hidden");
    sanityEl.title = st.sanity_warning;
    dotEl.className = "dot dot-grace";
  } else {
    sanityEl.classList.add("hidden");
    dotEl.className = "dot dot-healthy";
  }

  const graceItems = appState.channels.filter(c => c.status === "grace");
  document.getElementById("tab-count-channels").textContent = String(appState.channels.length);
  document.getElementById("tab-count-builder").textContent = String((appState.customCfg?.playlists || []).filter(p => p.host).length);
  document.getElementById("tab-count-diagnostics").textContent = String((st.diagnostics || []).length + graceItems.length);
  document.getElementById("tab-count-sources").textContent = String((appState.sourcesCfg?.sources || []).length);
}

function renderHealthCard() {
  const st = appState.status;
  if (!st) return;

  const total = Math.max(1, st.total_candidates || 0);
  const pct = st.total_candidates > 0 ? Math.round((st.working_count / st.total_candidates) * 100) : 0;
  document.getElementById("stat-working").textContent = String(st.working_count);
  document.getElementById("stat-rate").textContent = `${pct}%`;

  const livePct = (st.live_count / total) * 100;
  const gracePct = (st.grace_count / total) * 100;
  const dropPct = Math.max(0, 100 - livePct - gracePct);

  document.getElementById("bar-live").style.width = `${livePct.toFixed(2)}%`;
  document.getElementById("bar-grace").style.width = `${gracePct.toFixed(2)}%`;
  document.getElementById("bar-dropped").style.width = `${dropPct.toFixed(2)}%`;

  document.getElementById("legend-live").textContent = `Live ${st.live_count}`;
  document.getElementById("legend-grace").textContent = `Grace ${st.grace_count}`;
  document.getElementById("legend-dropped").textContent = `Dropped ${st.failed_count}`;

  const langBox = document.getElementById("stat-langs");
  langBox.replaceChildren();
  const langEntries = Object.entries(st.language_counts || {});
  if (!langEntries.length) {
    langBox.textContent = "—";
  } else {
    langEntries.forEach(([lang, count]) => {
      langBox.appendChild(el("div", "", `${lang}: ${count}`));
    });
  }

  document.getElementById("stat-grace").textContent = String(st.grace_count);
  document.getElementById("stat-failed").textContent = String(st.failed_count);
  document.getElementById("stat-geo").textContent = `${st.geo_blocked_count || 0} geo`;
}

function renderFilterOptions() {
  const langs = ["All", ...new Set(appState.channels.map(c => c.language).filter(Boolean))];
  const pillsWrap = document.getElementById("lang-pills");
  pillsWrap.replaceChildren();

  langs.forEach(lang => {
    const btn = el("button", `chip-btn${appState.lang === lang ? " active" : ""}`, lang);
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

function channelKey(ch, idx) {
  return `${ch.language}:${ch.name}:${ch.url || idx}`;
}

function renderChannels() {
  const q = appState.search.trim().toLowerCase();
  const filtered = appState.channels.filter(c => {
    if (appState.lang !== "All" && c.language !== appState.lang) return false;
    if (appState.category !== "All" && c.category !== appState.category) return false;
    if (q && !(`${c.name} ${c.group} ${c.category}`.toLowerCase().includes(q))) return false;
    return true;
  });

  const isFiltered = Boolean(q) || appState.lang !== "All" || appState.category !== "All";
  const countEl = document.getElementById("search-count");
  const searchInput = document.getElementById("channel-search");
  if (isFiltered) {
    countEl.textContent = `${filtered.length} match${filtered.length === 1 ? "" : "es"}`;
    countEl.classList.remove("hidden");
    searchInput.classList.add("has-count");
  } else {
    countEl.classList.add("hidden");
    searchInput.classList.remove("has-count");
  }

  const grid = document.getElementById("channels-grid");
  grid.replaceChildren();

  const moreWrap = document.getElementById("channels-more-wrap");
  if (!filtered.length) {
    moreWrap.classList.add("hidden");
    const empty = el("div", "card subcopy", "No matching channels.");
    empty.style.gridColumn = "1 / -1";
    empty.style.textAlign = "center";
    grid.appendChild(empty);
    return;
  }

  const limit = appState.showAll ? filtered.length : Math.min(filtered.length, PAGE_RENDER_CAP);
  const frag = document.createDocumentFragment();

  for (let i = 0; i < limit; i++) {
    const ch = filtered[i];
    const key = channelKey(ch, i);
    const isOpen = appState.expandedKey === key;
    const displayName = cleanChannelName(ch.name);

    const card = el("article", `ch-card${isOpen ? " is-open" : ""}`);
    card.dataset.key = key;

    const summary = el("button", "ch-summary");
    summary.type = "button";
    summary.setAttribute("aria-expanded", String(isOpen));
    summary.addEventListener("click", () => toggleChannelCard(card, summary, ch, key));

    const left = el("div", "ch-left");
    const avatar = el("span", "ch-logo");
    avatar.appendChild(el("span", "ch-logo-fallback", initials(displayName)));
    if (ch.logo && isSafeHTTPS(ch.logo)) {
      const img = document.createElement("img");
      img.src = ch.logo;
      img.alt = "";
      img.loading = "lazy";
      img.decoding = "async";
      img.referrerPolicy = "no-referrer";
      img.addEventListener("load", () => {
        img.classList.add("is-loaded");
      });
      img.addEventListener("error", () => {
        img.remove();
      });
      if (img.complete && img.naturalWidth > 0) {
        img.classList.add("is-loaded");
      }
      avatar.appendChild(img);
    }

    const meta = el("div", "ch-meta");
    const titleRow = el("div", "ch-title-row");
    const titleEl = el("span", "ch-title", displayName);
    titleEl.title = ch.name;
    titleRow.appendChild(titleEl);
    if (ch.resolution) {
      titleRow.appendChild(el("span", "res-pill mono", ch.resolution));
    }
    meta.appendChild(titleRow);
    meta.appendChild(el("div", "ch-sub", `${ch.language} · ${ch.category}`));

    left.append(avatar, meta);

    const right = el("div", "ch-right");
    const dot = el("span", `dot ${ch.status === "grace" ? "dot-grace" : "dot-healthy"}`);
    dot.title = ch.status === "grace" ? "Grace window" : "Live";
    right.append(dot, createChevronSVG());

    summary.append(left, right);
    card.appendChild(summary);

    if (isOpen) {
      card.appendChild(buildChannelDrawer(ch));
    }

    frag.appendChild(card);
  }

  grid.appendChild(frag);
  if (filtered.length > limit) {
    moreWrap.classList.remove("hidden");
    document.getElementById("show-all-channels-btn").textContent = `Show all ${filtered.length} channels`;
  } else {
    moreWrap.classList.add("hidden");
  }
}

function closeOpenChannelCard() {
  const prevOpen = document.querySelector("#channels-grid .ch-card.is-open");
  if (prevOpen) {
    prevOpen.classList.remove("is-open");
    const prevBtn = prevOpen.querySelector(".ch-summary");
    if (prevBtn) prevBtn.setAttribute("aria-expanded", "false");
    const prevDrawer = prevOpen.querySelector(".ch-drawer");
    if (prevDrawer) prevDrawer.remove();
  }
  appState.expandedKey = null;
}

function toggleChannelCard(card, summary, ch, key) {
  const wasOpen = appState.expandedKey === key;
  closeOpenChannelCard();
  if (wasOpen) return;

  appState.expandedKey = key;
  card.classList.add("is-open");
  summary.setAttribute("aria-expanded", "true");
  card.appendChild(buildChannelDrawer(ch));
}

function buildChannelDrawer(ch) {
  const drawer = el("div", "ch-drawer");

  const metaRow = el("div", "drawer-meta");
  const infoParts = [];
  if (ch.codec) infoParts.push(`Codec: ${ch.codec}`);
  if (appState.status?.updated_at) infoParts.push(`Checked ${formatRelative(appState.status.updated_at)}`);
  metaRow.appendChild(el("span", "mono", infoParts.join(" · ") || "Verified stream"));

  if (ch.status === "grace") {
    const label = ch.failure_reason ? `Grace (${ch.failure_reason})` : "Grace retry";
    metaRow.appendChild(el("span", "pill pill-grace", label));
  } else {
    metaRow.appendChild(el("span", "pill pill-healthy", "Healthy"));
  }
  drawer.appendChild(metaRow);

  if (ch.url && isSafeHTTPorHTTPS(ch.url)) {
    drawer.appendChild(el("div", "drawer-url mono", ch.url));

    const actions = el("div", "drawer-actions");
    const copyBtn = el("button", "btn btn-primary", "Copy Link");
    copyBtn.type = "button";
    copyBtn.addEventListener("click", async () => {
      try {
        await navigator.clipboard.writeText(ch.url);
        showToast(`Copied stream URL for ${cleanChannelName(ch.name)}`);
      } catch {
        showToast("Copy failed — copy URL shown above");
      }
    });

    const openLink = el("a", "btn btn-secondary", "Open Stream");
    openLink.href = ch.url;
    openLink.target = "_blank";
    openLink.rel = "noopener noreferrer";
    openLink.title = "Plays directly in Safari/mobile or opens .m3u8 for VLC";

    actions.append(copyBtn, openLink);
    drawer.appendChild(actions);
  }

  return drawer;
}

function formatReasonBadge(reason) {
  switch (reason) {
    case "geo_blocked":
      return "Geo · 403";
    case "timeout":
      return "Timeout";
    case "http_error":
      return "HTTP Error";
    case "invalid_hls":
      return "Dead HLS";
    case "network_error":
      return "Network";
    case "ffprobe_failed":
      return "No Stream";
    default:
      return reason || "Failed";
  }
}

function renderDiagnostics() {
  const st = appState.status;
  const diags = st?.diagnostics || [];

  const epgCard = document.getElementById("epg-health-card");
  let epgSites = [];
  if (epgCard) {
    const epg = st?.epg;
    if (epg) {
      epgCard.classList.remove("hidden");
      const matched = epg.matched_channels || 0;
      const total = epg.total_channels || 0;
      const missing = Math.max(0, total - matched);
      const pct = epg.coverage_pct || (total > 0 ? Math.round((matched / total) * 100) : 0);
      epgSites = Array.isArray(epg.sites) ? epg.sites : [];

      document.getElementById("epg-matched-num").textContent = `${matched} / ${total}`;
      const covPill = document.getElementById("epg-coverage-pill");
      covPill.textContent = `${pct}%`;
      covPill.className = `pill tabular ${pct >= 40 ? "pill-healthy" : "pill-grace"}`;

      const warnPill = document.getElementById("epg-warning-pill");
      warnPill.classList.toggle("hidden", !epg.warning);
      if (epg.warning) warnPill.title = epg.warning;

      const matchedPct = total > 0 ? (matched / total) * 100 : 0;
      document.getElementById("epg-bar-matched").style.width = `${matchedPct.toFixed(2)}%`;
      document.getElementById("epg-bar-missing").style.width = `${Math.max(0, 100 - matchedPct).toFixed(2)}%`;
      document.getElementById("epg-legend-matched").textContent = `Matched ${matched}`;
      document.getElementById("epg-legend-missing").textContent = `No guide ${missing}`;

      const progs = Number(epg.programme_count || 0).toLocaleString();
      document.getElementById("epg-meta-line").textContent = `${progs} programmes · Updated ${formatRelative(epg.updated_at)}`;
      document.getElementById("epg-url-text").textContent = epg.url || new URL("epg.xml.gz", window.location.href).href;
    } else {
      epgCard.classList.add("hidden");
    }
  }

  const healthRow = document.getElementById("source-health-row");
  healthRow.replaceChildren();
  (st?.sources || []).forEach(src => {
    const pill = el("span", `pill ${src.method === "failed" ? "pill-grace" : "pill-dropped"}`, `${src.label}: ${src.method} (${src.channel_count})`);
    if (src.detail) pill.title = src.detail;
    healthRow.appendChild(pill);
  });

  const deadItems = diags.filter(d => d.reason !== "geo_blocked");
  const geoItems = diags.filter(d => d.reason === "geo_blocked");
  const graceItems = appState.channels.filter(c => c.status === "grace").map(c => ({
    name: c.name,
    language: c.language,
    group: c.group,
    reason: c.failure_reason || "timeout",
    detail: c.failure_detail || "Kept in playlist during 1-fail grace window",
    fail_count: c.fail_count || 1,
  }));

  const epgRows = epgSites.map(s => {
    const detailParts = [];
    if (s.channels) detailParts.push(`${s.channels} ch`);
    if (s.programs) detailParts.push(`${Number(s.programs).toLocaleString()} programmes`);
    if (s.detail) detailParts.push(s.detail);
    return {
      name: s.site,
      detail: detailParts.join(" · ") || "—",
      status: s.status || "skipped",
    };
  });

  const groups = [
    { key: "dead", title: "Dead / Timeout", pillClass: "pill-dropped", items: deadItems, emptyMsg: "No dead or timed-out streams." },
    { key: "geo", title: "Geo-Blocked (Cloud Runner)", pillClass: "pill-dropped", items: geoItems, emptyMsg: "No geo-blocked streams detected." },
    { key: "grace", title: "Grace Window (Retrying)", pillClass: "pill-grace", items: graceItems, emptyMsg: "No channels currently in grace window." },
  ];
  if (epgRows.length) {
    groups.push({ key: "epg", title: "EPG Guide Sources", pillClass: "pill-dropped", items: epgRows, isEPG: true, emptyMsg: "No EPG guide sites reported." });
  }

  const container = document.getElementById("diag-groups");
  container.replaceChildren();

  groups.forEach(grp => {
    const isOpen = Boolean(appState.diagOpen[grp.key]);
    const wrap = el("div", `diag-group${isOpen ? " is-open" : ""}`);

    const head = el("button", "diag-group-head");
    head.type = "button";
    head.setAttribute("aria-expanded", String(isOpen));
    head.addEventListener("click", () => {
      appState.diagOpen[grp.key] = !isOpen;
      renderDiagnostics();
    });

    const left = el("div", "diag-group-title");
    left.appendChild(el("span", "", grp.title));
    left.appendChild(el("span", `pill tabular ${grp.pillClass}`, String(grp.items.length)));
    head.append(left, createChevronSVG());
    wrap.appendChild(head);

    if (isOpen) {
      const list = el("div", "diag-list");
      if (!grp.items.length) {
        const emptyRow = el("div", "diag-row subcopy", grp.emptyMsg);
        list.appendChild(emptyRow);
      } else {
        const frag = document.createDocumentFragment();
        grp.items.forEach(item => {
          const row = el("div", "diag-row");
          const info = el("div", "diag-info");
          info.appendChild(el("div", `diag-name${grp.isEPG ? " mono" : ""}`, item.name));
          if (grp.isEPG) {
            info.appendChild(el("div", "diag-detail tabular", item.detail));
            const pillCls = item.status === "ok"
              ? "pill-healthy"
              : (item.status === "fallback" || item.status === "geo_blocked" || item.status === "error" ? "pill-grace" : "pill-dropped");
            const pillLabel = item.status === "ok" ? "Active" : (item.status === "fallback" ? "Fallback" : (item.status === "geo_blocked" ? "Geo-blocked" : (item.status === "error" ? "Error" : "Skipped")));
            row.append(info, el("span", `pill ${pillCls}`, pillLabel));
          } else {
            const subText = [item.group || item.language, item.detail, item.fail_count ? `${item.fail_count}x` : ""]
              .filter(Boolean)
              .join(" · ");
            info.appendChild(el("div", "diag-detail", subText));
            const badge = el("span", `pill mono ${grp.pillClass}`, formatReasonBadge(item.reason));
            row.append(info, badge);
          }
          frag.appendChild(row);
        });
        list.appendChild(frag);
      }
      wrap.appendChild(list);
    }

    container.appendChild(wrap);
  });
}

function setSourcesDirty(dirty) {
  appState.sourcesDirty = dirty;
  const badge = document.getElementById("sources-dirty-badge");
  if (badge) badge.classList.toggle("hidden", !dirty);
}

function renderSources() {
  setSourcesDirty(appState.sourcesDirty);
  const list = document.getElementById("sources-list");
  list.replaceChildren();
  const sources = appState.sourcesCfg?.sources || [];

  document.getElementById("tab-count-sources").textContent = String(sources.length);

  if (!sources.length) {
    list.appendChild(el("div", "card subcopy", "No playlist sources configured."));
    return;
  }

  sources.sort((a, b) => (a.priority ?? 999) - (b.priority ?? 999));

  sources.forEach((src, idx) => {
    const item = el("div", "source-item");
    const meta = el("div", "source-meta");
    meta.appendChild(el("div", "source-title", `#${idx + 1} ${src.label} (${src.id})`));
    meta.appendChild(el("div", "source-url mono", (src.urls || [])[0] || "API-only"));

    const actions = el("div", "row-gap");

    const upBtn = el("button", "btn btn-secondary", "Up");
    upBtn.type = "button";
    upBtn.disabled = idx === 0;
    upBtn.addEventListener("click", () => moveSource(idx, -1));

    const downBtn = el("button", "btn btn-secondary", "Down");
    downBtn.type = "button";
    downBtn.disabled = idx === sources.length - 1;
    downBtn.addEventListener("click", () => moveSource(idx, 1));

    const toggleBtn = el("button", `btn btn-secondary`, src.enabled ? "Enabled" : "Paused");
    toggleBtn.type = "button";
    toggleBtn.addEventListener("click", () => {
      src.enabled = !src.enabled;
      appState.sourcesDirty = true;
      renderSources();
    });

    const delBtn = el("button", "btn btn-secondary", "Remove");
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
  document.querySelectorAll(".seg-tab").forEach(btn => {
    const active = btn.dataset.tab === tab;
    btn.classList.toggle("active", active);
    btn.setAttribute("aria-selected", String(active));
  });
  ["channels", "builder", "diagnostics", "sources"].forEach(id => {
    document.getElementById(`tab-${id}`).classList.toggle("hidden", id !== tab);
  });
  if (tab === "builder" && !appState.catalogLoaded && !appState.catalogLoading) {
    loadCatalog();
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

function encodeBase64UTF8(str) {
  const bytes = new TextEncoder().encode(str);
  let bin = "";
  for (const b of bytes) {
    bin += String.fromCharCode(b);
  }
  return btoa(bin);
}

function setSyncUI(active, message) {
  appState.syncing = active;
  document.getElementById("sync-now-btn").disabled = active;
  document.getElementById("sync-icon").classList.toggle("is-spinning", active);
  if (message) {
    document.getElementById("sync-meta").textContent = message;
  } else {
    renderHeader();
  }
}

async function pollGitHubWorkflow(slug, pat) {
  const headers = {
    Authorization: `Bearer ${pat}`,
    Accept: "application/vnd.github+json",
    "X-GitHub-Api-Version": "2022-11-28",
  };
  for (let attempt = 0; attempt < 36; attempt++) {
    await new Promise(r => setTimeout(r, 6000));
    try {
      const res = await fetch(`https://api.github.com/repos/${slug}/actions/workflows/sync.yml/runs?per_page=1`, { headers });
      if (!res.ok) continue;
      const data = await res.json();
      const latest = (data.workflow_runs || [])[0];
      if (!latest) continue;
      if (latest.status === "completed") {
        setSyncUI(true, "Deploy finishing… refreshing dashboard");
        await new Promise(r => setTimeout(r, 5000));
        await loadData();
        setSyncUI(false);
        showToast(latest.conclusion === "success" ? "Sync complete — dashboard updated" : `Sync finished (${latest.conclusion})`);
        return;
      }
      setSyncUI(true, `Syncing in GitHub Actions (${latest.status})…`);
    } catch {
      // keep polling quietly
    }
  }
  setSyncUI(false);
  showToast("Sync still running in GitHub Actions");
}

async function triggerWorkflow(slug, pat) {
  const branch = localStorage.getItem(STORAGE_BRANCH) || "main";
  setSyncUI(true, "Triggering GitHub Actions sync…");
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
    setSyncUI(true, "Sync queued in GitHub Actions…");
    pollGitHubWorkflow(slug, pat);
  } catch (err) {
    setSyncUI(false);
    showToast(`Sync trigger failed (${err.message})`);
  }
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

    setSourcesDirty(false);
    showToast("Saved config/sources.json — GitHub Actions rebuild started");
    setSyncUI(true, "Rebuild queued in GitHub Actions…");
    pollGitHubWorkflow(slug, pat);
  } catch (err) {
    showToast(err.message || "Failed to save to GitHub");
  } finally {
    btn.disabled = !getPAT();
  }
}

function bindEvents() {
  document.querySelectorAll(".seg-tab").forEach(btn => {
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

  document.getElementById("copy-url-btn").addEventListener("click", async function() {
    const btn = this;
    try {
      await navigator.clipboard.writeText(getPlaylistPublicURL());
      btn.textContent = "Copied!";
      btn.classList.add("is-copied");
      showToast("Copied permanent playlist.m3u URL");
      setTimeout(() => {
        btn.textContent = "Copy M3U";
        btn.classList.remove("is-copied");
      }, 2000);
    } catch {
      showToast("Copy failed — copy the link shown in the header");
    }
  });

  const copyEPGBtn = document.getElementById("copy-epg-url-btn");
  if (copyEPGBtn) {
    copyEPGBtn.addEventListener("click", async () => {
      const target = document.getElementById("epg-url-text")?.textContent || new URL("epg.xml.gz", window.location.href).href;
      try {
        await navigator.clipboard.writeText(target);
        showToast("Copied permanent epg.xml.gz URL");
      } catch {
        showToast("Copy failed — copy URL shown above");
      }
    });
  }

  document.getElementById("sync-now-btn").addEventListener("click", async () => {
    if (appState.syncing) return;
    const pat = getPAT();
    const slug = detectRepoSlug();
    if (!pat || !/^[\w.-]+\/[\w.-]+$/.test(slug)) {
      if (slug) {
        window.open(`https://github.com/${slug}/actions`, "_blank", "noopener,noreferrer");
      } else {
        showToast("Connect your repo token in Sources to trigger sync from here");
      }
      return;
    }
    await triggerWorkflow(slug, pat);
  });

  document.getElementById("export-diag-csv-btn").addEventListener("click", () => {
    const diags = appState.status?.diagnostics || [];
    const graceItems = appState.channels.filter(c => c.status === "grace").map(c => ({
      name: c.name,
      language: c.language,
      group: c.group,
      reason: c.failure_reason || "grace",
      detail: c.failure_detail || "Grace window",
      fail_count: c.fail_count || 1,
    }));
    const rows = [...diags, ...graceItems];
    if (!rows.length) {
      showToast("No diagnostics entries to export");
      return;
    }
    const header = ["Channel", "Language", "Group", "Reason", "Detail", "Consecutive Fails"].map(csvCell).join(",");
    const lines = rows.map(d => [d.name, d.language, d.group, d.reason, d.detail, d.fail_count].map(csvCell).join(","));
    const stamp = (appState.status?.updated_at || new Date().toISOString()).slice(0, 10);
    triggerDownload(`streamsync-diagnostics-${stamp}.csv`, [header, ...lines].join("\n") + "\n", "text/csv;charset=utf-8");
    showToast(`Exported ${rows.length} diagnostics rows (CSV)`);
  });

  document.getElementById("export-diag-json-btn").addEventListener("click", () => {
    if (!appState.status) {
      showToast("No diagnostics data loaded");
      return;
    }
    const graceItems = appState.channels.filter(c => c.status === "grace");
    const payload = { ...appState.status, grace_items: graceItems };
    const stamp = (appState.status.updated_at || new Date().toISOString()).slice(0, 10);
    triggerDownload(`streamsync-diagnostics-${stamp}.json`, JSON.stringify(payload, null, 2) + "\n", "application/json");
    showToast("Exported diagnostics report (JSON)");
  });

  document.getElementById("toggle-token-btn").addEventListener("click", () => {
    const panel = document.getElementById("token-panel");
    panel.classList.toggle("hidden");
    const slugInput = document.getElementById("repo-slug-input");
    if (!slugInput.value) slugInput.value = detectRepoSlug();
    document.getElementById("repo-branch-input").value = localStorage.getItem(STORAGE_BRANCH) || "main";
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

    e.target.reset();
    document.getElementById("new-exclude-not247").checked = true;
    appState.sourcesDirty = true;
    renderSources();
    showToast(getPAT() ? `Added "${label}" — click Save & Sync to commit` : `Added "${label}" to local list`);
  });

  document.getElementById("download-json-btn").addEventListener("click", () => {
    if (!appState.sourcesCfg) return;
    triggerDownload("sources.json", JSON.stringify(appState.sourcesCfg, null, 2) + "\n", "application/json");
    showToast("Downloaded sources.json");
  });

  document.getElementById("commit-sources-btn").addEventListener("click", commitSourcesToGitHub);

  const topBtn = document.getElementById("back-to-top-btn");
  window.addEventListener("scroll", () => {
    topBtn.classList.toggle("hidden", window.scrollY <= 500);
  }, { passive: true });
  topBtn.addEventListener("click", () => {
    window.scrollTo({ top: 0, behavior: "smooth" });
  });

  document.addEventListener("keydown", e => {
    const tag = (document.activeElement?.tagName || "").toUpperCase();
    const inInput = tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT";
    if (e.key === "/" && !inInput && !e.metaKey && !e.ctrlKey && !e.altKey) {
      e.preventDefault();
      if (appState.tab === "builder") {
        document.getElementById("builder-search").focus();
        return;
      }
      if (appState.tab !== "channels") switchTab("channels");
      document.getElementById("channel-search").focus();
      return;
    }
    if (e.key === "Escape") {
      const searchEl = document.getElementById("channel-search");
      if (document.activeElement === searchEl && searchEl.value) {
        searchEl.value = "";
        appState.search = "";
        appState.showAll = false;
        renderChannels();
        return;
      }
      const bSearch = document.getElementById("builder-search");
      if (bSearch && document.activeElement === bSearch && bSearch.value) {
        bSearch.value = "";
        appState.builderSearch = "";
        appState.builderLimit = CATALOG_RENDER_CAP;
        renderBuilderCatalog();
        return;
      }
      if (appState.expandedKey) {
        closeOpenChannelCard();
      }
    }
  });

  bindBuilderEvents();
}

/* ==================== Channel Builder ==================== */

function slugifyName(raw) {
  return String(raw || "")
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 48) || "custom-list";
}

function uniqueCustomSlug(base) {
  const clean = slugifyName(base);
  const used = new Set((appState.customCfg?.playlists || []).map(p => p.id));
  if (!used.has(clean)) return clean;
  let n = 2;
  while (used.has(`${clean.slice(0, 44)}-${n}`)) n++;
  return `${clean.slice(0, 44)}-${n}`;
}

function getActiveCustomPlaylist() {
  const list = appState.customCfg?.playlists || [];
  if (!list.length) return null;
  let found = list.find(p => p.id === appState.activeCustomID);
  if (!found) {
    found = list[0];
    appState.activeCustomID = found.id;
  }
  return found;
}

function getCustomPublicURL(slug) {
  return new URL(`custom/${slug}.m3u`, window.location.href).href;
}

function setCustomDirty(dirty) {
  appState.customDirty = dirty;
  const badge = document.getElementById("builder-dirty-badge");
  if (badge) badge.classList.toggle("hidden", !dirty);
  if (!getPAT() && dirty) {
    try {
      localStorage.setItem(STORAGE_CUSTOM_DRAFTS, JSON.stringify(appState.customCfg));
    } catch {
      // ignore storage quota errors
    }
  }
}

function channelRefKey(ref) {
  if (ref.channel_id) return `id:${ref.channel_id}#${ref.feed || ""}`;
  return `url:${String(ref.fallback_url || "").trim().toLowerCase()}`;
}

function catalogEntryKey(item) {
  if (item.i) return `id:${item.i}#${item.f || ""}`;
  return `url:${String(item.u || "").trim().toLowerCase()}`;
}

let regionDisplay;
try {
  regionDisplay = new Intl.DisplayNames(["en"], { type: "region" });
} catch {
  regionDisplay = null;
}

function getCountryLabel(code) {
  if (!code) return "";
  const upper = String(code).toUpperCase();
  if (appState.countryNames[upper]) return appState.countryNames[upper];
  if (regionDisplay) {
    try {
      const label = regionDisplay.of(upper);
      if (label && label !== upper) return label;
    } catch {
      // ignore invalid region code
    }
  }
  return upper;
}

function getLanguageLabel(code) {
  if (!code) return "";
  const lower = String(code).toLowerCase();
  return appState.languageNames[lower] || lower.toUpperCase();
}

async function loadCatalog() {
  appState.catalogLoading = true;
  appState.catalogError = "";
  renderBuilderCatalog();
  try {
    const ver = appState.status?.updated_at ? `?v=${encodeURIComponent(appState.status.updated_at)}` : "";
    const res = await fetch(`data/catalog.json${ver}`, { cache: "no-cache" });
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    const data = await res.json();
    appState.catalog = Array.isArray(data.items) ? data.items : [];
    appState.countryNames = data.countries && typeof data.countries === "object" ? data.countries : {};
    appState.languageNames = data.languages && typeof data.languages === "object" ? data.languages : {};
    appState.catalogMeta = { count: data.count || appState.catalog.length, updated_at: data.updated_at };
    appState.catalogLoaded = true;
    populateBuilderFilters();
  } catch (err) {
    appState.catalogError = err.message || "Could not load catalog.json";
  } finally {
    appState.catalogLoading = false;
    renderBuilderCatalog();
  }
}

function populateBuilderFilters() {
  const countries = new Set();
  const langs = new Set();
  const cats = new Set();
  for (const item of appState.catalog) {
    if (item.c) countries.add(item.c);
    (item.l || []).forEach(l => langs.add(l));
    (item.g || []).forEach(g => cats.add(g));
  }
  const fill = (id, allLabel, values, labelFn) => {
    const sel = document.getElementById(id);
    if (!sel) return;
    const prev = sel.value;
    sel.replaceChildren();
    const first = el("option", "", allLabel);
    first.value = "All";
    sel.appendChild(first);
    [...values]
      .map(v => ({ value: v, label: labelFn ? labelFn(v) : v }))
      .sort((a, b) => a.label.localeCompare(b.label))
      .forEach(({ value, label }) => {
        const opt = el("option", "", label);
        opt.value = value;
        sel.appendChild(opt);
      });
    sel.value = values.has(prev) ? prev : "All";
  };
  fill("builder-country-filter", "All Countries", countries, getCountryLabel);
  fill("builder-lang-filter", "All Languages", langs, getLanguageLabel);
  fill("builder-category-filter", "All Categories", cats);
}

function renderBuilder() {
  renderBuilderPlaylistBar();
  renderBuilderCatalog();
  renderBuilderSelected();
  const tabCount = document.getElementById("tab-count-builder");
  if (tabCount) {
    tabCount.textContent = String((appState.customCfg?.playlists || []).filter(p => p.host).length);
  }
}

function renderBuilderPlaylistBar() {
  const strip = document.getElementById("builder-playlist-strip");
  const metaWrap = document.getElementById("builder-active-meta");
  const dirtyBadge = document.getElementById("builder-dirty-badge");
  if (!strip || !metaWrap) return;

  if (dirtyBadge) dirtyBadge.classList.toggle("hidden", !appState.customDirty);
  strip.replaceChildren();
  const lists = appState.customCfg?.playlists || [];

  if (!lists.length) {
    strip.appendChild(el("span", "subcopy", "No custom playlists yet — click + New List to start."));
    metaWrap.classList.add("hidden");
    return;
  }

  const active = getActiveCustomPlaylist();
  lists.forEach(pl => {
    const btn = el("button", `builder-pl-pill${pl.id === active?.id ? " active" : ""}`);
    btn.type = "button";
    btn.appendChild(el("span", `dot-sm ${pl.host ? "dot-healthy" : "dot-dropped"}`));
    btn.appendChild(el("span", "", pl.name));
    btn.appendChild(el("span", "tab-num tabular", String((pl.channels || []).length)));
    btn.addEventListener("click", () => {
      appState.activeCustomID = pl.id;
      renderBuilder();
    });
    strip.appendChild(btn);
  });

  metaWrap.classList.remove("hidden");
  document.getElementById("builder-list-name").value = active.name;
  document.getElementById("builder-list-slug").value = active.id;
  document.getElementById("builder-list-host").checked = Boolean(active.host);

  const pill = document.getElementById("builder-host-pill");
  const urlEl = document.getElementById("builder-list-url");
  const copyBtn = document.getElementById("builder-copy-url-btn");

  if (active.host) {
    pill.textContent = "Hosted";
    pill.className = "pill pill-healthy";
    urlEl.textContent = getCustomPublicURL(active.id);
    copyBtn.disabled = false;
  } else {
    pill.textContent = "Draft";
    pill.className = "pill pill-dropped";
    urlEl.textContent = "Not hosted — download .m3u or enable Host on Pages";
    copyBtn.disabled = true;
  }
}

function renderBuilderCatalog() {
  const badge = document.getElementById("builder-catalog-badge");
  const results = document.getElementById("builder-results");
  const moreWrap = document.getElementById("builder-more-wrap");
  const countEl = document.getElementById("builder-match-count");
  const searchInput = document.getElementById("builder-search");
  if (!results) return;

  results.replaceChildren();
  moreWrap.classList.add("hidden");

  if (appState.catalogLoading) {
    badge.textContent = "Loading catalog…";
    results.appendChild(el("div", "card subcopy", "Loading unverified channel index…"));
    return;
  }
  if (appState.catalogError) {
    badge.textContent = "Catalog unavailable";
    results.appendChild(el("div", "card subcopy", `Could not load data/catalog.json (${appState.catalogError}). Run iptv-sync without --skip-catalog.`));
    return;
  }
  if (!appState.catalogLoaded) {
    badge.textContent = "Catalog lazy-loads";
    results.appendChild(el("div", "card subcopy", "Open Builder tab to load searchable global catalog."));
    return;
  }

  badge.textContent = `${appState.catalog.length.toLocaleString()} indexed · unverified`;

  const q = appState.builderSearch.trim().toLowerCase();
  const filtered = appState.catalog.filter(item => {
    if (appState.builderCountry !== "All" && item.c !== appState.builderCountry) return false;
    if (appState.builderLang !== "All" && !(item.l || []).includes(appState.builderLang)) return false;
    if (appState.builderCategory !== "All" && !(item.g || []).includes(appState.builderCategory)) return false;
    if (appState.builderHideNot247 && (item.t || []).some(t => t.toLowerCase() === "not 24/7")) return false;
    if (q) {
      const hay = [
        item.n,
        ...(item.a || []),
        item.i,
        item.c,
        getCountryLabel(item.c),
        ...(item.l || []),
        ...(item.l || []).map(getLanguageLabel),
        ...(item.g || []),
      ]
        .filter(Boolean)
        .join(" ")
        .toLowerCase();
      if (!hay.includes(q)) return false;
    }
    return true;
  });

  const isFiltered = Boolean(q) || appState.builderCountry !== "All" || appState.builderLang !== "All" || appState.builderCategory !== "All";
  if (isFiltered) {
    countEl.textContent = `${filtered.length} match${filtered.length === 1 ? "" : "es"}`;
    countEl.classList.remove("hidden");
    searchInput.classList.add("has-count");
  } else {
    countEl.classList.add("hidden");
    searchInput.classList.remove("has-count");
  }

  if (!filtered.length) {
    results.appendChild(el("div", "card subcopy", "No matching channels in catalog."));
    return;
  }

  const active = getActiveCustomPlaylist();
  const selectedKeys = new Set((active?.channels || []).map(channelRefKey));
  const limit = Math.min(filtered.length, appState.builderLimit);
  const frag = document.createDocumentFragment();

  for (let i = 0; i < limit; i++) {
    const item = filtered[i];
    const key = catalogEntryKey(item);
    const added = selectedKeys.has(key);

    const card = el("article", `builder-cat-card${added ? " is-added" : ""}`);
    const left = el("div", "ch-left");

    const avatar = el("span", "ch-logo");
    avatar.appendChild(el("span", "ch-logo-fallback", initials(item.n)));
    if (item.o && isSafeHTTPS(item.o)) {
      const img = document.createElement("img");
      img.src = item.o;
      img.alt = "";
      img.loading = "lazy";
      img.decoding = "async";
      img.referrerPolicy = "no-referrer";
      img.addEventListener("load", () => img.classList.add("is-loaded"));
      img.addEventListener("error", () => img.remove());
      avatar.appendChild(img);
    }

    const meta = el("div", "ch-meta");
    const titleRow = el("div", "ch-title-row");
    titleRow.appendChild(el("span", "ch-title", item.n));
    if (item.q) titleRow.appendChild(el("span", "res-pill mono", item.q));
    meta.appendChild(titleRow);

    const subParts = [];
    if ((item.l || []).length) subParts.push(item.l.map(getLanguageLabel).join(", "));
    if ((item.g || []).length) subParts.push(item.g[0]);
    if ((item.a || []).length) subParts.push(`aka ${item.a.slice(0, 2).join(", ")}`);
    meta.appendChild(el("div", "ch-sub", subParts.join(" · ") || item.i || "Unmapped stream"));

    const badges = el("div", "builder-cat-badges");
    if (item.c) badges.appendChild(el("span", "pill pill-dropped", getCountryLabel(item.c)));
    badges.appendChild(el("span", "pill pill-dropped tabular", `${item.s || 1} stream${(item.s || 1) > 1 ? "s" : ""}`));
    (item.t || []).forEach(lbl => {
      badges.appendChild(el("span", "pill pill-grace", lbl));
    });
    meta.appendChild(badges);

    left.append(avatar, meta);

    const actionBtn = el("button", `btn ${added ? "btn-secondary" : "btn-primary"}`, added ? "Added" : "+ Add");
    actionBtn.type = "button";
    actionBtn.addEventListener("click", () => toggleCatalogChannel(item));
    card.append(left, actionBtn);
    frag.appendChild(card);
  }

  results.appendChild(frag);
  if (filtered.length > limit) {
    moreWrap.classList.remove("hidden");
    document.getElementById("builder-show-more-btn").textContent = `Show more (${filtered.length - limit} remaining)`;
  }
}

function getStatusMapForPlaylist(plID) {
  const map = new Map();
  const st = (appState.customStatus?.playlists || []).find(p => p.id === plID);
  if (!st) return map;
  (st.channels || []).forEach(c => {
    const key = c.channel_id ? `id:${c.channel_id}#${c.feed || ""}` : `url:${String(c.url || "").trim().toLowerCase()}`;
    map.set(key, c);
  });
  return map;
}

function renderBuilderSelected() {
  const titleEl = document.getElementById("builder-selected-title");
  const summaryEl = document.getElementById("builder-selected-summary");
  const listEl = document.getElementById("builder-selected-list");
  const mobileCount = document.getElementById("builder-mobile-count");
  const optFailover = document.getElementById("builder-opt-failover");
  const optGroup = document.getElementById("builder-opt-group");
  if (!listEl) return;

  listEl.replaceChildren();
  const active = getActiveCustomPlaylist();
  if (!active) {
    titleEl.textContent = "No list selected";
    summaryEl.textContent = "Create a custom list to begin";
    mobileCount.textContent = "0";
    listEl.appendChild(el("div", "diag-row subcopy", "Click + New List above, then pick channels from the catalog."));
    return;
  }

  const channels = active.channels || [];
  mobileCount.textContent = String(channels.length);
  titleEl.textContent = active.name;
  optFailover.checked = Boolean(active.auto_failover);
  optGroup.value = active.group_mode || "category";

  const stObj = (appState.customStatus?.playlists || []).find(p => p.id === active.id);
  summaryEl.textContent = stObj && active.host
    ? `${channels.length} saved · ${stObj.working_count} working (${stObj.failed_count} failed)`
    : `${channels.length} channel${channels.length === 1 ? "" : "s"} · ${active.host ? "pending sync" : "draft"}`;

  if (!channels.length) {
    listEl.appendChild(el("div", "diag-row subcopy", "No channels added yet. Click + Add on any search result."));
    return;
  }

  const statusMap = getStatusMapForPlaylist(active.id);
  const frag = document.createDocumentFragment();

  channels.forEach((ref, idx) => {
    const row = el("div", "builder-sel-row");
    const meta = el("div", "builder-sel-meta");
    const titleLine = el("div", "builder-sel-title");
    titleLine.appendChild(el("span", "tab-num tabular", `${idx + 1}.`));
    titleLine.appendChild(el("span", "builder-sel-name", ref.name || ref.channel_id || "Channel"));

    const st = statusMap.get(channelRefKey(ref));
    if (st) {
      if (st.status === "live") {
        titleLine.appendChild(el("span", "pill pill-healthy", st.backup_used ? "Backup" : "Live"));
      } else if (st.status === "grace") {
        titleLine.appendChild(el("span", "pill pill-grace", "Grace"));
      } else if (st.status === "failed") {
        titleLine.appendChild(el("span", "pill pill-dropped", st.failure_reason || "Failed"));
      } else {
        titleLine.appendChild(el("span", "pill pill-dropped", "Draft"));
      }
    } else {
      titleLine.appendChild(el("span", "pill pill-dropped", active.host ? "Pending" : "Draft"));
    }

    meta.appendChild(titleLine);
    const subParts = [];
    if (ref.channel_id) subParts.push(ref.feed ? `${ref.channel_id}@${ref.feed}` : ref.channel_id);
    if (st?.resolution) subParts.push(st.resolution);
    if (subParts.length) meta.appendChild(el("div", "ch-sub mono", subParts.join(" · ")));

    const actions = el("div", "builder-sel-actions");
    const up = el("button", "builder-mini-btn", "↑");
    up.type = "button";
    up.title = "Move up";
    up.disabled = idx === 0;
    up.addEventListener("click", () => moveCustomChannel(idx, -1));

    const down = el("button", "builder-mini-btn", "↓");
    down.type = "button";
    down.title = "Move down";
    down.disabled = idx === channels.length - 1;
    down.addEventListener("click", () => moveCustomChannel(idx, 1));

    const rm = el("button", "builder-mini-btn", "×");
    rm.type = "button";
    rm.title = "Remove channel";
    rm.addEventListener("click", () => {
      active.channels.splice(idx, 1);
      setCustomDirty(true);
      renderBuilder();
    });

    actions.append(up, down, rm);
    row.append(meta, actions);
    frag.appendChild(row);
  });

  listEl.appendChild(frag);
}

function moveCustomChannel(idx, delta) {
  const active = getActiveCustomPlaylist();
  if (!active) return;
  const target = idx + delta;
  if (target < 0 || target >= active.channels.length) return;
  const arr = active.channels;
  [arr[idx], arr[target]] = [arr[target], arr[idx]];
  setCustomDirty(true);
  renderBuilderSelected();
}

function ensureActiveCustomPlaylist() {
  let active = getActiveCustomPlaylist();
  if (active) return active;
  if (!appState.customCfg) appState.customCfg = { version: 1, playlists: [] };
  const pl = {
    id: uniqueCustomSlug("favorites"),
    name: "Favorites",
    host: false,
    group_mode: "category",
    auto_failover: true,
    channels: [],
  };
  appState.customCfg.playlists.push(pl);
  appState.activeCustomID = pl.id;
  return pl;
}

function toggleCatalogChannel(item) {
  const active = ensureActiveCustomPlaylist();
  const key = catalogEntryKey(item);
  const idx = (active.channels || []).findIndex(ref => channelRefKey(ref) === key);
  if (idx >= 0) {
    active.channels.splice(idx, 1);
  } else {
    if (active.channels.length >= 500) {
      showToast("Max 500 channels per custom playlist");
      return;
    }
    const ref = { name: item.n, fallback_url: item.u };
    if (item.i) ref.channel_id = item.i;
    if (item.f) ref.feed = item.f;
    active.channels.push(ref);
  }
  setCustomDirty(true);
  renderBuilder();
}

function buildCustomM3U(pl) {
  const epgURL = appState.status?.epg?.url || "";
  const header = epgURL && isSafeHTTPorHTTPS(epgURL)
    ? `#EXTM3U x-tvg-url="${epgURL}" url-tvg="${epgURL}"`
    : "#EXTM3U";
  const lines = [header];
  const catalogByKey = new Map(appState.catalog.map(it => [catalogEntryKey(it), it]));
  (pl.channels || []).forEach(ref => {
    if (!ref.fallback_url || !isSafeHTTPorHTTPS(ref.fallback_url)) return;
    const meta = catalogByKey.get(channelRefKey(ref));
    let grp = pl.name;
    if (pl.group_mode === "country") {
      grp = getCountryLabel(meta?.c) || "Global";
    } else if (pl.group_mode === "category") {
      grp = meta?.g?.[0] || "General";
    }
    const attrs = [];
    if (ref.channel_id) attrs.push(`tvg-id="${ref.feed ? `${ref.channel_id}@${ref.feed}` : ref.channel_id}"`);
    if (meta?.o && isSafeHTTPS(meta.o)) attrs.push(`tvg-logo="${meta.o}"`);
    attrs.push(`group-title="${String(grp).replace(/"/g, "'")}"`);
    const safeName = String(ref.name || ref.channel_id || "Channel").replace(/[\r\n]/g, " ");
    lines.push(`#EXTINF:-1 ${attrs.join(" ")},${safeName}`);
    lines.push(ref.fallback_url);
  });
  return lines.join("\n") + "\n";
}

async function commitCustomPlaylistsToGitHub() {
  const pat = getPAT();
  const slug = detectRepoSlug();
  const branch = localStorage.getItem(STORAGE_BRANCH) || "main";
  if (!pat || !/^[\w.-]+\/[\w.-]+$/.test(slug)) {
    showToast("Connect your GitHub token & owner/repo first");
    return;
  }

  for (const pl of appState.customCfg.playlists || []) {
    if (!CUSTOM_SLUG_RE.test(pl.id)) {
      showToast(`Invalid URL slug "${pl.id}" — use lowercase letters, numbers, and hyphens`);
      return;
    }
    if (!pl.name.trim()) {
      showToast("Every custom playlist must have a name");
      return;
    }
  }

  const btn = document.getElementById("builder-save-sync-btn");
  btn.disabled = true;
  try {
    const apiBase = `https://api.github.com/repos/${slug}/contents/config/custom-playlists.json`;
    const headers = {
      Authorization: `Bearer ${pat}`,
      Accept: "application/vnd.github+json",
      "X-GitHub-Api-Version": "2022-11-28",
    };

    let sha;
    const getRes = await fetch(`${apiBase}?ref=${encodeURIComponent(branch)}`, { headers });
    if (getRes.ok) {
      const current = await getRes.json();
      sha = current.sha;
    } else if (getRes.status !== 404) {
      throw new Error(`GitHub read failed (${getRes.status})`);
    }

    const body = {
      message: "chore: update custom playlists via StreamSync builder",
      content: encodeBase64UTF8(JSON.stringify(appState.customCfg, null, 2) + "\n"),
      branch,
    };
    if (sha) body.sha = sha;

    const putRes = await fetch(apiBase, {
      method: "PUT",
      headers: { ...headers, "Content-Type": "application/json" },
      body: JSON.stringify(body),
    });
    if (!putRes.ok) throw new Error(`GitHub save failed (${putRes.status})`);

    localStorage.removeItem(STORAGE_CUSTOM_DRAFTS);
    setCustomDirty(false);
    showToast("Saved config/custom-playlists.json — rebuild started");
    setSyncUI(true, "Rebuild queued in GitHub Actions…");
    pollGitHubWorkflow(slug, pat);
  } catch (err) {
    showToast(err.message || "Failed to save custom playlists");
  } finally {
    btn.disabled = !getPAT();
  }
}

function bindBuilderEvents() {
  document.getElementById("builder-new-list-btn").addEventListener("click", () => {
    if ((appState.customCfg.playlists || []).length >= 20) {
      showToast("Max 20 custom playlists reached");
      return;
    }
    const name = `Custom List ${(appState.customCfg.playlists || []).length + 1}`;
    const pl = {
      id: uniqueCustomSlug(name),
      name,
      host: false,
      group_mode: "category",
      auto_failover: true,
      channels: [],
    };
    appState.customCfg.playlists.push(pl);
    appState.activeCustomID = pl.id;
    setCustomDirty(true);
    renderBuilder();
    document.getElementById("builder-list-name").focus();
    document.getElementById("builder-list-name").select();
  });

  document.getElementById("builder-list-name").addEventListener("input", e => {
    const active = getActiveCustomPlaylist();
    if (!active) return;
    active.name = e.target.value;
    setCustomDirty(true);
    renderBuilderSelected();
    const activePill = document.querySelector(".builder-pl-pill.active span:nth-child(2)");
    if (activePill) activePill.textContent = active.name || "Untitled";
  });

  document.getElementById("builder-list-slug").addEventListener("change", e => {
    const active = getActiveCustomPlaylist();
    if (!active) return;
    const candidate = slugifyName(e.target.value);
    if (!CUSTOM_SLUG_RE.test(candidate)) {
      showToast("Slug must be lowercase letters, numbers, and hyphens");
      e.target.value = active.id;
      return;
    }
    const dup = appState.customCfg.playlists.some(p => p !== active && p.id === candidate);
    if (dup) {
      showToast(`Slug "${candidate}" is already used`);
      e.target.value = active.id;
      return;
    }
    active.id = candidate;
    appState.activeCustomID = candidate;
    setCustomDirty(true);
    renderBuilderPlaylistBar();
  });

  document.getElementById("builder-list-host").addEventListener("change", e => {
    const active = getActiveCustomPlaylist();
    if (!active) return;
    active.host = e.target.checked;
    setCustomDirty(true);
    renderBuilderPlaylistBar();
    renderBuilderSelected();
    document.getElementById("tab-count-builder").textContent = String(appState.customCfg.playlists.filter(p => p.host).length);
  });

  document.getElementById("builder-copy-url-btn").addEventListener("click", async () => {
    const active = getActiveCustomPlaylist();
    if (!active || !active.host) return;
    try {
      await navigator.clipboard.writeText(getCustomPublicURL(active.id));
      showToast(`Copied custom/${active.id}.m3u URL`);
    } catch {
      showToast("Copy failed — copy URL shown above");
    }
  });

  document.getElementById("builder-delete-list-btn").addEventListener("click", () => {
    const active = getActiveCustomPlaylist();
    if (!active) return;
    const idx = appState.customCfg.playlists.indexOf(active);
    if (idx < 0) return;
    appState.customCfg.playlists.splice(idx, 1);
    appState.activeCustomID = appState.customCfg.playlists[0]?.id || null;
    setCustomDirty(true);
    renderBuilder();
    showToast(`Deleted "${active.name}"`);
  });

  document.getElementById("builder-search").addEventListener("input", e => {
    appState.builderSearch = e.target.value;
    appState.builderLimit = CATALOG_RENDER_CAP;
    renderBuilderCatalog();
  });
  document.getElementById("builder-country-filter").addEventListener("change", e => {
    appState.builderCountry = e.target.value;
    appState.builderLimit = CATALOG_RENDER_CAP;
    renderBuilderCatalog();
  });
  document.getElementById("builder-lang-filter").addEventListener("change", e => {
    appState.builderLang = e.target.value;
    appState.builderLimit = CATALOG_RENDER_CAP;
    renderBuilderCatalog();
  });
  document.getElementById("builder-category-filter").addEventListener("change", e => {
    appState.builderCategory = e.target.value;
    appState.builderLimit = CATALOG_RENDER_CAP;
    renderBuilderCatalog();
  });
  document.getElementById("builder-hide-not247").addEventListener("change", e => {
    appState.builderHideNot247 = e.target.checked;
    appState.builderLimit = CATALOG_RENDER_CAP;
    renderBuilderCatalog();
  });
  document.getElementById("builder-show-more-btn").addEventListener("click", () => {
    appState.builderLimit += CATALOG_RENDER_CAP;
    renderBuilderCatalog();
  });

  document.getElementById("builder-opt-failover").addEventListener("change", e => {
    const active = getActiveCustomPlaylist();
    if (!active) return;
    active.auto_failover = e.target.checked;
    setCustomDirty(true);
  });
  document.getElementById("builder-opt-group").addEventListener("change", e => {
    const active = getActiveCustomPlaylist();
    if (!active) return;
    active.group_mode = e.target.value;
    setCustomDirty(true);
  });

  document.getElementById("builder-clear-list-btn").addEventListener("click", () => {
    const active = getActiveCustomPlaylist();
    if (!active) return;
    active.channels = [];
    setCustomDirty(true);
    renderBuilder();
  });

  document.getElementById("builder-download-m3u-btn").addEventListener("click", () => {
    const active = getActiveCustomPlaylist();
    if (!active || !(active.channels || []).length) {
      showToast("Add at least 1 channel first");
      return;
    }
    triggerDownload(`${active.id}.m3u`, buildCustomM3U(active), "audio/x-mpegurl;charset=utf-8");
    showToast(`Downloaded ${active.id}.m3u (unverified)`);
  });

  document.getElementById("builder-download-json-btn").addEventListener("click", () => {
    triggerDownload("custom-playlists.json", JSON.stringify(appState.customCfg, null, 2) + "\n", "application/json");
    showToast("Downloaded custom-playlists.json");
  });

  document.getElementById("builder-save-sync-btn").addEventListener("click", commitCustomPlaylistsToGitHub);

  const viewCatBtn = document.getElementById("builder-view-catalog-btn");
  const viewListBtn = document.getElementById("builder-view-list-btn");
  const catPane = document.getElementById("builder-catalog-pane");
  const listPane = document.getElementById("builder-list-pane");

  viewCatBtn.addEventListener("click", () => {
    appState.builderMobileView = "catalog";
    viewCatBtn.classList.add("active");
    viewListBtn.classList.remove("active");
    catPane.classList.remove("hidden-mobile");
    listPane.classList.add("hidden-mobile");
  });
  viewListBtn.addEventListener("click", () => {
    appState.builderMobileView = "list";
    viewListBtn.classList.add("active");
    viewCatBtn.classList.remove("active");
    listPane.classList.remove("hidden-mobile");
    catPane.classList.add("hidden-mobile");
  });
}

initTheme();
updateTokenUI();
bindEvents();
loadData();
