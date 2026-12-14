// Start page: the desktop, the programs from config.yaml and the open windows. A program opens in the stream page
// (?app=N or ?window=ID) on its own virtual monitor in the size of the browser window.
"use strict";

const $ = (id) => document.getElementById(id);
const REFRESH_MS = 5000;

// Lucide: app-window
const APP_ICON = '<svg viewBox="0 0 24 24"><rect x="2" y="4" width="20" height="16" rx="2"/><path d="M10 4v4"/><path d="M2 8h20"/><path d="M6 4v4"/></svg>';

function baseName(path) {
  return (path || "").split(/[\\/]/).pop();
}

function tile(href, name, sub, streamed, cls) {
  const a = document.createElement("a");
  a.className = cls;
  a.href = href;
  if (cls === "tile") a.insertAdjacentHTML("beforeend", APP_ICON);
  const n = document.createElement("span");
  n.className = "name";
  n.textContent = name;
  const s = document.createElement("span");
  s.className = "sub";
  s.textContent = sub;
  a.append(n, s);
  if (streamed) {
    const d = document.createElement("span");
    d.className = "live";
    d.title = "Somebody is watching it right now";
    a.append(d);
  }
  return a;
}

async function refresh() {
  let data;
  try {
    const r = await fetch("/api/apps", { cache: "no-store" });
    if (r.status === 401) { location.href = "/login"; return; }
    if (!r.ok) throw new Error(`HTTP ${r.status}`);
    data = await r.json();
  } catch (e) {
    $("error").textContent = `The server does not answer (${e.message}).`;
    $("error").hidden = false;
    return;
  }
  $("error").hidden = true;
  $("apps").replaceChildren(...data.apps.map((a) =>
    tile(`/?app=${a.id}`, a.name, baseName(a.path), a.streamed, "tile")));
  $("apps-empty").hidden = data.apps.length > 0;
  $("windows").replaceChildren(...data.windows.map((w) =>
    tile(`/?window=${encodeURIComponent(w.id)}`, w.title, baseName(w.exe), w.streamed, "row")));
  $("windows-empty").hidden = data.windows.length > 0;
}

refresh();
setInterval(() => { if (!document.hidden) refresh(); }, REFRESH_MS);
document.addEventListener("visibilitychange", () => { if (!document.hidden) refresh(); });
