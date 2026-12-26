#!/usr/bin/env node
/**
 * Targeted, geo-block-resilient wrapper around iptv-org/epg.
 * Reads cache/epg-plan.json, probes each site with 1 channel before grabbing
 * the rest, fails over uncovered channels to the next site in site_order,
 * and writes cache/epg-grab-report.json for Go's streaming XMLTV merger.
 */
import { spawn } from "node:child_process";
import fs from "node:fs";
import path from "node:path";

const planPath = process.argv[2] || "cache/epg-plan.json";
const reportPath = process.argv[3] || "cache/epg-grab-report.json";
const epgRepoDir = process.env.IPTV_ORG_EPG_DIR || ".epg-grabber";
const workDir = path.resolve("cache/epg-work");

function escapeXML(val) {
  return String(val ?? "")
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&apos;");
}

function writeChannelsXML(filePath, site, entries) {
  const lines = [
    '<?xml version="1.0" encoding="UTF-8"?>',
    "<channels>",
  ];
  for (const e of entries) {
    lines.push(
      `  <channel site="${escapeXML(site)}" site_id="${escapeXML(e.site_id)}" lang="${escapeXML(e.lang || "en")}" xmltv_id="${escapeXML(e.tvg_id)}">${escapeXML(e.name || e.tvg_id)}</channel>`
    );
  }
  lines.push("</channels>");
  fs.writeFileSync(filePath, lines.join("\n") + "\n", "utf8");
}

function runGrab(channelsFile, outputFile, days, timeoutSec) {
  return new Promise(resolve => {
    const args = [
      "run",
      "grab",
      "---",
      `--channels=${channelsFile}`,
      `--output=${outputFile}`,
      `--days=${days}`,
      "--maxConnections=4",
      "--timeout=15000",
    ];
    let stdout = "";
    let stderr = "";
    let timedOut = false;

    const child = spawn("npm", args, {
      cwd: epgRepoDir,
      stdio: ["ignore", "pipe", "pipe"],
      env: { ...process.env, NODE_NO_WARNINGS: "1" },
    });

    const timer = setTimeout(() => {
      timedOut = true;
      child.kill("SIGTERM");
      setTimeout(() => child.kill("SIGKILL"), 3000).unref();
    }, timeoutSec * 1000);

    child.stdout.on("data", chunk => {
      stdout += chunk.toString();
      if (stdout.length > 20000) stdout = stdout.slice(-20000);
    });
    child.stderr.on("data", chunk => {
      stderr += chunk.toString();
      if (stderr.length > 20000) stderr = stderr.slice(-20000);
    });
    child.on("close", code => {
      clearTimeout(timer);
      resolve({ code, timedOut, log: `${stdout}\n${stderr}` });
    });
    child.on("error", err => {
      clearTimeout(timer);
      resolve({ code: -1, timedOut: false, log: err.message });
    });
  });
}

function extractCoveredIDs(xmlPath) {
  const covered = new Set();
  if (!fs.existsSync(xmlPath)) return { covered, programCount: 0 };
  const text = fs.readFileSync(xmlPath, "utf8");
  const re = /<programme\b[^>]*\bchannel="([^"]+)"/g;
  let count = 0;
  let m;
  while ((m = re.exec(text)) !== null) {
    count++;
    covered.add(m[1]);
  }
  return { covered, programCount: count };
}

function looksGeoBlocked(logText) {
  return /\b(403|451|forbidden|geo.?block|access denied|cloudflare|blocked)\b/i.test(logText);
}

async function main() {
  fs.mkdirSync(workDir, { recursive: true });
  const report = { sites: [] };

  if (!fs.existsSync(planPath)) {
    fs.writeFileSync(reportPath, JSON.stringify(report, null, 2) + "\n");
    return;
  }

  const plan = JSON.parse(fs.readFileSync(planPath, "utf8"));
  if (!fs.existsSync(path.join(epgRepoDir, "package.json"))) {
    console.warn(`grab-epg: ${epgRepoDir} not found; skipping direct grab`);
    fs.writeFileSync(reportPath, JSON.stringify(report, null, 2) + "\n");
    return;
  }

  const days = Number(plan.days) || 2;
  const siteTimeoutSec = Number(plan.site_timeout_sec) || 90;
  const probeTimeoutSec = Number(plan.probe_timeout_sec) || 12;
  const siteOrder = Array.isArray(plan.site_order) ? plan.site_order : [];
  const planned = Array.isArray(plan.planned_channels) ? plan.planned_channels : [];
  const covered = new Set();

  for (const site of siteOrder) {
    const entries = [];
    for (const ch of planned) {
      if (covered.has(ch.tvg_id)) continue;
      const cand = (ch.candidates || []).find(c => c.site === site);
      if (cand) {
        entries.push({
          tvg_id: ch.tvg_id,
          name: ch.name,
          site_id: cand.site_id,
          lang: cand.lang || "en",
        });
      }
    }

    if (entries.length === 0) {
      report.sites.push({ site, status: "skipped", channels: 0, programs: 0, detail: "all channels covered by earlier sites" });
      continue;
    }

    const safeSite = site.replace(/[^a-zA-Z0-9._-]/g, "_");
    const outFile = path.join(workDir, `${safeSite}.xml`);

    // Pre-flight 1-channel probe when grabbing more than 2 channels so blocked sites fail fast.
    if (entries.length > 2) {
      const probeChannels = path.join(workDir, `${safeSite}.probe.channels.xml`);
      const probeOut = path.join(workDir, `${safeSite}.probe.xml`);
      writeChannelsXML(probeChannels, site, [entries[0]]);
      const probe = await runGrab(probeChannels, probeOut, 1, probeTimeoutSec);
      const probeStats = extractCoveredIDs(probeOut);
      if (probe.timedOut || probeStats.programCount === 0) {
        const blocked = looksGeoBlocked(probe.log);
        const status = blocked ? "geo_blocked" : "error";
        const detail = probe.timedOut
          ? `probe timeout (${probeTimeoutSec}s) — failing over`
          : blocked
            ? "probe returned 403/geo-block — failing over"
            : "probe returned 0 programmes — failing over";
        console.log(`[EPG] ${site}: ${status} (${detail})`);
        report.sites.push({ site, status, channels: 0, programs: 0, detail });
        continue;
      }
    }

    const chFile = path.join(workDir, `${safeSite}.channels.xml`);
    writeChannelsXML(chFile, site, entries);
    console.log(`[EPG] grabbing ${entries.length} channels from ${site} (${days}d)...`);
    const res = await runGrab(chFile, outFile, days, siteTimeoutSec);
    const stats = extractCoveredIDs(outFile);

    if (stats.programCount === 0) {
      const blocked = looksGeoBlocked(res.log);
      const status = blocked ? "geo_blocked" : "error";
      const detail = res.timedOut
        ? `timeout (${siteTimeoutSec}s)`
        : blocked
          ? "HTTP 403 / geo-blocked"
          : `0 programmes (exit ${res.code})`;
      console.log(`[EPG] ${site}: ${status} (${detail})`);
      report.sites.push({ site, status, channels: 0, programs: 0, detail });
      continue;
    }

    for (const id of stats.covered) covered.add(id);
    console.log(`[EPG] ${site}: ok (${stats.covered.size}/${entries.length} channels, ${stats.programCount} programmes)`);
    report.sites.push({
      site,
      status: "ok",
      channels: stats.covered.size,
      programs: stats.programCount,
      file: outFile,
      detail: res.timedOut ? "partial (timeout hit)" : "",
    });
  }

  fs.mkdirSync(path.dirname(path.resolve(reportPath)), { recursive: true });
  fs.writeFileSync(reportPath, JSON.stringify(report, null, 2) + "\n", "utf8");
}

main().catch(err => {
  console.warn(`[EPG] fatal wrapper error: ${err.message}`);
  process.exit(0); // Never fail playlist publishing due to EPG issues.
});
