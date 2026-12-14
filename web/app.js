// winstream client: WebSocket -> WebCodecs VideoDecoder -> canvas, input goes back as JSON.
// Protocol: see docs/protocol.md
import { setupInput } from "./input.js";
import { setupClipboard } from "./clipboard.js";
import { setupCursor } from "./cursor.js";
import { setupManage } from "./manage.js";
import { setupAudio, audioSupported } from "./audio.js";
import { setupMic } from "./mic.js";
import { setupQuality, CAUSE } from "./quality.js";
import { setupDock } from "./dock.js";

const MSG_VIDEO = 1, MSG_AUDIO = 2;
const FLAG_KEY = 1;
const HEADER = 14;
const BACKLOG_LIMIT = 30; // frames in the decoder queue (~0.5 s)
const CLOSE_MODE = 4001; // like closeMode in the server
const CLOSE_ENDED = 4002; // closeEnded on the server: do not reconnect automatically

const $ = (id) => document.getElementById(id);
const canvas = $("screen");
const ctx2d = canvas.getContext("2d", { alpha: false, desynchronized: true });
const statsEl = $("stats");

let ws = null;
let decoder = null;
let streamCfg = null;
let waitKey = true;
let retryMs = 500, retryTimer = 0;
let waitSince = 0; // how long we have been waiting for a sign of life from the server (0 = just got one)
let connectStart = 0;
let connectMs = null;
let clockOffsetUs = null; // server time - local time
let rttMs = null;
let serverVersion = null;
let guest = false; // opened through a view-only link

// Screen of this window (?screen=N, 0 = primary screen) and what the server reports about it.
const homeIdx = Math.max(0, parseInt(new URLSearchParams(location.search).get("screen") || "0", 10) || 0);
// A single program instead of a screen (Appstream): ?app=N from the apps list or ?window=ID of an open window.
const pageParams = new URLSearchParams(location.search);
const appQuery = pageParams.has("app") ? `app=${encodeURIComponent(pageParams.get("app"))}`
  : pageParams.has("window") ? `window=${encodeURIComponent(pageParams.get("window"))}` : "";
const appMode = appQuery !== "";
document.body.classList.toggle("app", appMode);
let screenIdx = homeIdx; // the button "other monitor" only changes this window, see switchScreen
let screenInfo = null;
let netPercent = 100; // share of the bitrate, lowered by the server on a slow network
let sentSize = null;
let resizeTimer = null;
const RESIZE_DELAY = 1000; // only follow once the window size has been stable for 1 s (every change costs ~0.7 s of still picture)

// Settings, remembered per browser (not per window). Bitrate and frame rate: 0 = default of the server.
const PREFS_KEY = "winstream.settings";
const prefs = { color: "auto", mbit: 0, fps: 0, fit: "fit", cursor: "direct", touch: "trackpad" };
function loadPrefs() {
  try { Object.assign(prefs, JSON.parse(localStorage.getItem(PREFS_KEY) || "{}")); } catch { /* then the defaults */ }
}
loadPrefs();

// Full colour resolution (H.264 4:4:4) keeps coloured text sharp, but browsers only decode it in software. If one
// cannot keep up, it stays at 4:2:0 for a day with "Automatic".
const FULL_CODEC = "avc1.f40032", NO_FULL_KEY = "winstream.no444", NO_FULL_MS = 24 * 3600 * 1000;
let fullSupported = false;
async function detectFullColor() {
  try {
    const s = await VideoDecoder.isConfigSupported({ codec: FULL_CODEC, optimizeForLatency: true, codedWidth: 1920, codedHeight: 1200 });
    fullSupported = !!s.supported;
  } catch { /* then 4:2:0 */ }
}
const fullPaused = () => Date.now() - (+localStorage.getItem(NO_FULL_KEY) || 0) < NO_FULL_MS;
const isFull = () => !!streamCfg && streamCfg.codec.startsWith("avc1.f4");
function serverPrefs() {
  const full = fullSupported && (prefs.color === "full" || (prefs.color === "auto" && !fullPaused()));
  return { full, mbit: prefs.mbit, fps: prefs.fps, cursor: prefs.cursor === "direct" };
}
// The server restarts the encoder if anything changes; so a keyframe arrives by itself.
function sendPrefs(reason) {
  send({ type: "settings", ...serverPrefs(), code: reason });
}
function pauseFullColor(reason) {
  localStorage.setItem(NO_FULL_KEY, String(Date.now()));
  waitKey = true;
  sendPrefs(reason);
  updateSettingsUi();
}

const st = {
  frames: 0, bytes: 0, latSum: 0, latN: 0, idr: 0, decErr: 0, fps: 0, mbit: 0, lat: null,
  // Diagnosis: gaps while receiving (network) and time from receiving to output (decoder)
  maxGap: 0, netGap: 0, gaps40: 0, decSum: 0, decN: 0, decMax: 0,
};
let lastArrival = 0;
const pings = []; // {rtt, offset} in µs
// Shortest round trip of the last pings in ms: the network without queueing. The server uses it to tell a slow network from a
// browser that does not keep up.
const baseRttMs = () => (pings.length ? Math.min(...pings.map((p) => p.rtt)) / 1000 : 0);
let busyUntil = 0; // the server reported that this browser does not read the pictures fast enough
const arrivals = new Map(); // frame timestamp -> arrival time

const nowUs = () => (performance.timeOrigin + performance.now()) * 1000;

function setStatus(state, text) {
  $("status").dataset.state = state;
  $("status").dataset.level = "";
  $("status").title = text;
  $("status-text").textContent = text;
  $("status-ms").textContent = "";
}

const liveName = () => (screenInfo && screenInfo.count > 1 ? `Live · ${screenLabel()}` : "Live");

// While live, the dot shows how good the connection is, and the number below it the age of the picture.
const quality = setupQuality();
function updateQuality() {
  const s = $("status");
  if (s.dataset.state !== "live" || document.hidden || paused || !st.fps) return;
  const ms = st.lat === null ? rttMs : st.lat;
  const decode = st.decN ? st.decSum / st.decN : null;
  const q = quality.add({ rtt: rttMs, maxGap: st.netGap, percent: netPercent, decode, queue: decoder.decodeQueueSize,
    busy: performance.now() < busyUntil });
  s.dataset.level = q.level;
  const name = liveName();
  $("status-ms").textContent = ms === null ? "" : `${Math.round(Math.max(0, ms))} ms`;
  $("status-text").textContent = name;
  s.title = [name, CAUSE[q.cause], `Picture: ${st.lat === null ? "–" : `${Math.round(Math.max(0, st.lat))} ms`} old when it is shown`,
    `Network: ${rttMs === null ? "–" : `${rttMs.toFixed(1)} ms`} there and back, longest gap ${Math.round(st.netGap)} ms`,
    `Browser: ${decode === null ? "–" : `${decode.toFixed(1)} ms`} per picture`].join("\n");
}

function showMessage(text, reconnect = false) {

  $("message-text").textContent = text;
  $("btn-reconnect").hidden = !reconnect;
  $("btn-console").hidden = true;
  $("message").hidden = !text;
}

function send(obj) {
  if (ws && ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify(obj));
}

// Size of the picture area in CSS pixels plus pixel density. The server renders in display pixels and sets the
// Windows scaling to match: text stays sharp and equally large on Retina displays and phones.
const fixedSize = (new URLSearchParams(location.search).get("size") || "").match(/^(\d+)x(\d+)$/);
const zoomKey = appMode ? "winstream.zoom.app" : `winstream.zoom.${homeIdx}`; // remembered per screen
let zoom = parseInt(localStorage.getItem(zoomKey) || "100", 10) || 100;
function viewSize() {
  // ?size=1920x1080 forces a size (measurements with exactly 1080p).
  if (fixedSize) return { w: +fixedSize[1], h: +fixedSize[2], dpr: 1, zoom: 100 };
  const s = $("stage");
  return { w: Math.round(s.clientWidth), h: Math.round(s.clientHeight), dpr: window.devicePixelRatio || 1, zoom };
}

function sendSize(force) {
  // While the on-screen keyboard of a phone is open, the window only seems to shrink.
  if (!force && input && input.keyboardOpen()) return;
  const v = viewSize();
  if (!force && sentSize && sentSize.w === v.w && sentSize.h === v.h && sentSize.dpr === v.dpr && sentSize.zoom === v.zoom) return;
  sentSize = v;
  send({ type: "size", w: v.w, h: v.h, dpr: v.dpr, zoom: v.zoom, ...serverPrefs() });
}

function scheduleSize() {
  clearTimeout(resizeTimer);
  resizeTimer = setTimeout(() => sendSize(false), RESIZE_DELAY);
}
window.addEventListener("resize", scheduleSize);
// Window moved to a monitor with a different pixel density (does not always trigger resize).
(function watchDpr() {
  matchMedia(`(resolution: ${window.devicePixelRatio || 1}dppx)`).addEventListener("change", () => {
    scheduleSize();
    watchDpr();
  }, { once: true });
})();

function screenLabel() {
  return `Screen ${screenIdx + 1}`;
}

function updateScreenUi() {
  const count = screenInfo ? screenInfo.count : 1;
  document.title = appMode ? `${(screenInfo && screenInfo.app) || "Program"} – winstream`
    : count > 1 || screenIdx > 0 ? `winstream – ${screenLabel()}` : "winstream";
  $("zoom").disabled = !screenInfo || screenInfo.mode !== "virtual" && screenInfo.type !== "app"; // real monitors stay unchanged
  const on = !!screenInfo && screenInfo.mode === "physical";
  const mon = $("btn-monitors");
  mon.disabled = !screenInfo || !screenInfo.power;
  mon.setAttribute("aria-pressed", String(on));
  mon.title = on ? "Turn off the server's monitors" : "Turn on the server's monitors";
  const sw = $("btn-switch");
  sw.disabled = !on || count < 2;
  sw.title = sw.disabled
    ? "Show another monitor (only while the monitors are on)"
    : `Show monitor ${((screenIdx + 1) % count) + 1} in this window`;
  const b = $("btn-screen");
  b.disabled = count < 2;
  b.title = count < 2
    ? "No other screen available"
    : `Open screen ${((screenIdx + 1) % count) + 1} in a new window`;
}

// Shows the next physical monitor in this window. Virtual ones only come into being with their window and
// disappear without it, there is nothing to switch between.
function switchScreen() {
  if (!ws || !screenInfo || screenInfo.mode !== "physical" || screenInfo.count < 2) return;
  input.reset();
  screenIdx = (screenIdx + 1) % screenInfo.count;
  dropSocket();
  waitKey = true;
  connect();
}

function openNextScreen() {
  if (!screenInfo || screenInfo.count < 2) return;
  const next = (screenIdx + 1) % screenInfo.count;
  window.open(`${location.pathname}?screen=${next}`, `winstream-screen-${next}`, "popup,width=1280,height=800");
}

// Diagnosis for the server log: how fast does this browser decode, and with which hardware?
async function reportOverload() {
  const r = {
    kind: "overloaded", w: canvas.width, h: canvas.height, outFrames: st.frames, queue: decoder.decodeQueueSize,
    decMs: st.decN ? Math.round(st.decSum / st.decN) : null, hidden: document.hidden, hwDecode: null, ua: navigator.userAgent.slice(0, 120),
  };
  try {
    const s = await VideoDecoder.isConfigSupported({ codec: streamCfg.codec, hardwareAcceleration: "prefer-hardware", codedWidth: r.w, codedHeight: r.h });
    r.hwDecode = s.supported;
  } catch { /* only diagnostics */ }
  send({ type: "report", text: JSON.stringify(r) });
}

function requestIdr(reason) {
  st.idr++;
  waitKey = true;
  send({ type: "idr", code: reason });
}

function b64ToBytes(s) {
  const bin = atob(s);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

// ---- Latency measurement ----
// In the upper left corner the server shows a bar code with its time (winmgmt/clock_windows.go). It is read from
// the decoded picture right after it has been drawn to the canvas. The difference to the synchronized server
// time is the latency from the server's screen to the canvas (without the output to the client's screen,
// which adds about one more refresh).
const CLOCK_CELL = 8, CLOCK_H = 16, CLOCK_CELLS = 34;
const meas = { on: false, samples: [], dec: [], since: 0, misses: 0, secs: 0, canvas: null, ctx: null };

function readStamp(frame) {
  if (!meas.ctx) {
    meas.canvas = new OffscreenCanvas(CLOCK_CELLS * CLOCK_CELL, CLOCK_H);
    meas.ctx = meas.canvas.getContext("2d", { willReadFrequently: true });
  }
  const w = CLOCK_CELLS * CLOCK_CELL;
  meas.ctx.drawImage(frame, 0, 0, w, CLOCK_H, 0, 0, w, CLOCK_H);
  const d = meas.ctx.getImageData(0, CLOCK_H / 2, w, 1).data;
  const lum = (i) => { const o = (i * CLOCK_CELL + CLOCK_CELL / 2) * 4; return (d[o] + d[o + 1] + d[o + 2]) / 3; };
  if (lum(0) < 160 || lum(1) > 96) return null; // pattern is missing
  let v = 0;
  for (let i = 2; i < CLOCK_CELLS; i++) v = (v * 2) + (lum(i) > 128 ? 1 : 0);
  return v; // server UnixMilli mod 2^32
}

function measureFrame(frame) {
  if (clockOffsetUs === null || frame.displayWidth < CLOCK_CELLS * CLOCK_CELL) return;
  const stamp = readStamp(frame);
  if (stamp === null) { meas.misses++; return; }
  const serverMs = Math.floor((nowUs() + clockOffsetUs) / 1000) % 4294967296;
  let lat = serverMs - stamp;
  if (lat < -2147483648) lat += 4294967296;
  if (lat < -50 || lat > 5000) { meas.misses++; return; }
  meas.samples.push(lat);
}

function pct(sorted, p) {
  return sorted.length ? sorted[Math.min(sorted.length - 1, Math.floor(sorted.length * p))] : null;
}

let lastMeasReport = null;
function resetMeasure() {
  meas.samples = [];
  meas.dec = [];
  meas.misses = 0;
  meas.since = performance.now();
}

function measureSummary() {
  const dec = meas.dec.slice().sort((a, b) => a - b);
  const s = meas.samples.slice().sort((a, b) => a - b);
  const r = {
    n: s.length, misses: meas.misses, p50: pct(s, 0.5), p95: pct(s, 0.95), min: s[0] ?? null, max: s[s.length - 1] ?? null,
    fps: +((s.length + meas.misses) * 1000 / (performance.now() - meas.since)).toFixed(1),
    dec50: dec.length ? +pct(dec, 0.5).toFixed(1) : null, dec95: dec.length ? +pct(dec, 0.95).toFixed(1) : null, // arrival until the picture is ready
    w: canvas.width, h: canvas.height, rtt: rttMs === null ? null : +rttMs.toFixed(1),
    screen: screenIdx, mode: screenInfo ? screenInfo.mode : null, ua: navigator.userAgent.slice(0, 120),
  };
  resetMeasure();
  return r;
}

function setMeasure(on) {
  meas.on = on;
  resetMeasure();
  meas.secs = 0;
  lastMeasReport = null;
  send({ type: "measure", down: on });
  $("btn-measure").setAttribute("aria-pressed", String(on));
  if (on && statsEl.hidden) toggleStats();
}

// Size of the Windows screen. On a very slow network the picture arrives smaller and is enlarged again here.
function fullSize() {
  return screenInfo && screenInfo.w > canvas.width ? screenInfo : { w: canvas.width, h: canvas.height };
}

// 1:1: one picture pixel covers exactly one display pixel, so text stays sharp. If the picture does not fit into the
// window like that, it is fitted as usual (style.css).
function layoutCanvas() {
  const s = $("stage"), dpr = window.devicePixelRatio || 1, c = canvas.style;
  const size = fullSize(), w = size.w / dpr, h = size.h / dpr;
  const exact = prefs.fit === "exact" && connectMs !== null && w <= s.clientWidth + 1 && h <= s.clientHeight + 1;
  const mid = (free) => `${Math.max(0, Math.floor((free * dpr) / 2) / dpr)}px`; // to whole display pixels
  c.inset = exact ? `${mid(s.clientHeight - h)} auto auto ${mid(s.clientWidth - w)}` : "";
  c.width = exact ? `${w}px` : "";
  c.height = exact ? `${h}px` : "";
  cursor.layout();
}
const cursor = setupCursor({ canvas, overlay: $("cursor"), fullSize, send });
cursor.setDirect(prefs.cursor === "direct");
// With a captured mouse and after a touch there is no pointer of our own.
let lastPointer = matchMedia("(pointer: coarse)").matches ? "touch" : "mouse";
const updateFollow = () => cursor.setFollow(guest || lastPointer === "touch" || document.pointerLockElement === canvas);
for (const t of ["pointerdown", "pointermove"]) {
  canvas.addEventListener(t, (e) => {
    const kind = e.pointerType === "touch" ? "touch" : "mouse";
    if (kind !== lastPointer) { lastPointer = kind; updateFollow(); }
  });
}
document.addEventListener("pointerlockchange", updateFollow);
new ResizeObserver(layoutCanvas).observe($("stage"));

function onFrame(frame) {
  if (canvas.width !== frame.displayWidth || canvas.height !== frame.displayHeight) {
    canvas.width = frame.displayWidth;
    canvas.height = frame.displayHeight;
    layoutCanvas();
  }
  ctx2d.drawImage(frame, 0, 0);
  if (meas.on) measureFrame(frame);
  const arrived = arrivals.get(frame.timestamp);
  if (arrived !== undefined) {
    arrivals.delete(frame.timestamp);
    const d = performance.now() - arrived;
    st.decSum += d;
    if (meas.on) meas.dec.push(d);
    st.decN++;
    st.decMax = Math.max(st.decMax, d);
  }
  if (clockOffsetUs !== null) {
    // From the server receiving the frame until it is shown in the browser (without capture/encoding).
    const lat = (nowUs() + clockOffsetUs - frame.timestamp) / 1000;
    st.latSum += lat;
    st.latN++;
  }
  frame.close();
  st.frames++;
  if (connectMs === null) {
    connectMs = performance.now() - connectStart;
    layoutCanvas();
    if (autoMeasure && !meas.on) setMeasure(true);
    setStatus("live", liveName());
    showMessage("");
  }
}

function makeDecoder() {
  if (decoder && decoder.state !== "closed") decoder.close();
  decoder = new VideoDecoder({
    output: onFrame,
    error: (e) => {
      console.error("Decoder:", e);
      st.decErr++;
      if (isFull()) {
        fullSupported = false; // supposedly possible, but it fails: do not keep trying with "Full" either
        pauseFullColor(`decoder error: ${e.message}`.slice(0, 200));
      }
      if (streamCfg) configure(streamCfg, true);
      requestIdr("decoder error");
    },
  });
}

function configure(cfg, fresh) {
  if (fresh || !decoder || decoder.state === "closed") makeDecoder();
  decoder.configure({
    codec: cfg.codec,
    description: b64ToBytes(cfg.description),
    optimizeForLatency: true,
    hardwareAcceleration: "no-preference",
  });
  streamCfg = cfg;
  waitKey = true;
}

function onVideo(buf) {
  const dv = new DataView(buf);
  if (dv.getUint8(0) !== MSG_VIDEO || !decoder || decoder.state !== "configured") return;
  const key = (dv.getUint8(1) & FLAG_KEY) !== 0;
  st.bytes += buf.byteLength;
  const now = performance.now();
  if (lastArrival) {
    const gap = now - lastArrival;
    st.maxGap = Math.max(st.maxGap, gap);
    if (!key) st.netGap = Math.max(st.netGap, gap); // before a key frame the encoder usually restarted: not the network
    if (gap > 40) st.gaps40++;
  }
  lastArrival = now;
  if (waitKey && !key) return;
  if (!key && decoder.decodeQueueSize > BACKLOG_LIMIT) {
    // The decoder permanently lags behind: drop pictures instead of building up latency.
    // Short bursts (network jitter) clear up by themselves and must not cause an IDR,
    // because that costs ~350 ms of still picture.
    if (document.hidden) { // browsers slow down background tabs: no reason to lower the frame rate permanently
      setPaused(true);
      return;
    }
    reportOverload();
    if (isFull() && prefs.color === "auto") pauseFullColor("decoder backlog");
    else requestIdr("decoder backlog");
    return;
  }
  waitKey = false;
  const ts = Number(dv.getBigUint64(2));
  arrivals.set(ts, now);
  if (arrivals.size > 500) arrivals.clear(); // protection in case the decoder swallows frames
  decoder.decode(new EncodedVideoChunk({
    type: key ? "key" : "delta",
    timestamp: ts,
    data: new Uint8Array(buf, HEADER),
  }));
}

function onText(text) {
  let m;
  try { m = JSON.parse(text); } catch { return; }
  if (m.type === "hello") {
    // New server version since the page was loaded: reload, so that client and server match.
    if (serverVersion !== null && serverVersion !== m.version) location.reload();
    serverVersion = m.version;
    guest = !!m.guest;
    document.body.classList.toggle("guest", guest);
    updateFollow();
    $("btn-mic").hidden = !m.mic || !navigator.mediaDevices; // needs VB-CABLE on the server
  } else if (m.type === "micended") {
    mic.onEnded(m.text);
  } else if (m.type === "rec") {
    $("rec").hidden = !m.on || m.screen !== screenIdx;
  } else if (m.type === "config") {
    if (!streamCfg || streamCfg.codec !== m.codec || streamCfg.description !== m.description) {
      configure(m, false);
    }
  } else if (m.type === "screen" || m.type === "app") {
    screenInfo = m;
    if (m.type === "app") screenIdx = m.index; // slot on the server (recording indicator)
    updateScreenUi();
    if (connectMs !== null && $("status").dataset.state !== "live") setStatus("live", liveName());
  } else if (m.type === "cursor") {
    cursor.onShape(m);
  } else if (m.type === "cpos") {
    cursor.onPos(m);
  } else if (m.type === "net") {
    netPercent = m.percent;
  } else if (m.type === "clip") {
    clipboard.onServer(m);
  } else if (m.type === "busy") {
    // Fast network, but the pictures pile up on the server: this browser is too slow. Lower its load.
    busyUntil = performance.now() + 5000;
    reportOverload();
    if (isFull() && prefs.color === "auto") pauseFullColor("browser busy");
    else requestIdr("decoder backlog");
  } else if (m.type === "appclosed") {
    showMessage("The program was closed. Back to the start page …");
    setTimeout(() => { location.href = "/"; }, 1500);
  } else if (m.type === "error") {
    setStatus("error", "Error");
    showMessage(m.text);
  } else if (m.type === "pong") {
    const now = nowUs();
    const rtt = now - m.t;
    const offset = m.server - (m.t + rtt / 2);
    // The measurement with the shortest round trip is the most accurate (least queueing, most symmetric).
    // So the offset of the fastest of the last 20 pings applies.
    pings.push({ rtt, offset });
    if (pings.length > 20) pings.shift();
    clockOffsetUs = pings.reduce((a, b) => (b.rtt < a.rtt ? b : a)).offset;
    rttMs = rtt / 1000;
  }
}

// Gives up the connection without waiting for the server: close() alone only reports back after minutes on a dead network.
function dropSocket() {
  const old = ws;
  ws = null;
  if (!old) return;
  old.onopen = old.onmessage = old.onclose = null;
  old.close();
}

// The server sends pictures all the time and answers a ping every second. If it is silent, the connection is dead
// (Wi-Fi gone, computer back from standby, VM restarted hard), even if the browser still thinks it is open.
const DEAD_MS = 10000;
function checkAlive() {
  if (ws && waitSince && performance.now() - waitSince > DEAD_MS) {
    dropSocket();
    onLost(0);
  }
}

function onLost(code, reason = "") {
  ws = null;
  if (code === CLOSE_ENDED) {
    ended = true;
    trouble = false;
    mic.stop(); // do not keep listening for nobody
    setStatus("error", "Disconnected");
    showMessage(reason || "Disconnected", true);
    return;
  }
  // Monitors switched off or on: every window starts with its own screen again.
  if (code === CLOSE_MODE) screenIdx = homeIdx;
  // Sign-in expired or password changed: reload, the server redirects to the sign-in page.
  fetch("app.js", { method: "HEAD", cache: "no-store" })
    .then((r) => { if (r.status === 401) location.reload(); }).catch(() => {});
  setStatus("error", "Disconnected, trying again…");
  clearTimeout(retryTimer);
  retryTimer = setTimeout(connect, retryMs);
  retryMs = Math.min(retryMs * 2, 5000);
}

// Network is back or the window is visible again: do not wait for the next attempt.
function retryNow() {
  checkAlive();
  if (ws || !retryTimer) return;
  clearTimeout(retryTimer);
  connect();
}
window.addEventListener("online", retryNow);

// If nobody is looking (tab in the background, window minimized), the server soon stops sending pictures and only
// sends sound. Coming back restarts the encoder (about half a second), so not for every short change of tabs.
const PAUSE_AFTER_MS = 10000;
let paused = false, pauseTimer = 0;
function setPaused(on) {
  if (paused === on) return;
  paused = on;
  waitKey = true;
  send({ type: "visible", down: !on });
}
document.addEventListener("visibilitychange", () => {
  clearTimeout(pauseTimer);
  if (document.hidden) {
    pauseTimer = setTimeout(() => setPaused(true), PAUSE_AFTER_MS);
  } else {
    setPaused(false);
    retryNow();
  }
});

// No pictures although the page is visible: ask the server for the reason (RDP, lock screen, graphics card) and show it.
// Once the reason is gone, connect again, because screens may have changed meanwhile.
let ended = false; // disconnected on purpose
let trouble = false, noPicture = 0, abandoned = 0;
async function checkPicture() {
  noPicture = st.frames || paused || document.hidden || ended ? 0 : noPicture + 1;
  if (st.frames && trouble) { trouble = false; showMessage(""); setStatus("live", liveName()); }
  if (!noPicture) abandoned = 0;
  if (noPicture < 3 || (noPicture % 3 && !abandoned)) return;
  let h;
  try { h = await (await fetch("healthz", { cache: "no-store" })).json(); } catch { return; } // unreachable: onLost takes care
  if (!noPicture) return;
  // RDP was closed: nobody else needs the desktop, so fetch it without asking. Not at the first sight, because
  // it also looks like this for a moment while somebody signs in over RDP.
  abandoned = h.abandoned ? abandoned + 1 : 0;
  if (abandoned === 2 && !guest) $("btn-console").click();
  if (h.status !== "ok") {
    trouble = true;
    setStatus("error", "No picture");
    showMessage(!h.detached ? `${h.text}.` : "Windows is being used over Remote Desktop (RDP), or was left that way. There is no picture here until the desktop is back."
      + (guest ? "" : " Bringing it back ends the RDP connection, all programs keep running."));
    $("btn-console").hidden = !h.detached || guest;
  } else if (trouble || (connectMs === null && ws && noPicture >= 15)) {
    trouble = false;
    noPicture = 0;
    showMessage("");
    dropSocket();
    clearTimeout(retryTimer);
    connect();
  }
}
$("btn-console").addEventListener("click", async () => {
  $("btn-console").disabled = true;
  try {
    const r = await fetch("api/console", { method: "POST" });
    if (!r.ok) toast(`Did not work: ${(await r.text()).trim()}`, 8000);
  } catch { toast("The server does not answer", 8000); }
  $("btn-console").disabled = false;
});

function connect() {
  retryTimer = 0;
  ended = false;
  waitSince = performance.now();
  setStatus("connecting", "Connecting…");
  connectStart = performance.now();
  connectMs = null;
  streamCfg = null;
  quality.reset();
  const proto = location.protocol === "https:" ? "wss:" : "ws:";
  ws = new WebSocket(`${proto}//${location.host}/ws?${appMode ? appQuery : `screen=${screenIdx}`}`);
  ws.binaryType = "arraybuffer";
  ws.onopen = () => {
    retryMs = 500;
    setStatus("connecting", "Waiting for picture…");
    send({ type: "ping", t: nowUs(), rtt: baseRttMs() });
    sendSize(true); // registers the screen; virtual monitors are created in this size
    if (paused) send({ type: "visible", down: false });
    audio.onOpen();
    mic.onOpen();
    cursor.onOpen();
  };
  ws.onmessage = (ev) => {
    waitSince = 0;
    if (typeof ev.data === "string") onText(ev.data);
    else if (new Uint8Array(ev.data, 0, 1)[0] === MSG_AUDIO) audio.onPacket(ev.data);
    else onVideo(ev.data);
  };
  ws.onclose = (ev) => onLost(ev.code, ev.reason);
}

// Age of the sound that can be heard right now, to compare it with the latency of the picture.
function audioLine() {
  const a = audio.stats;
  const age = a.ts === null || clockOffsetUs === null ? "–" : `${((performance.timeOrigin + a.at) + (clockOffsetUs - a.ts) / 1000 + a.outputMs).toFixed(0)} ms`;
  return `Sound    age ${age}, buffer ${(a.buffered * 1000).toFixed(0)}/${(a.target * 1000).toFixed(0)} ms, dropouts ${a.underruns}`;
}

function updateStats() {
  checkAlive();
  checkPicture();
  st.fps = st.frames;
  st.mbit = (st.bytes * 8) / 1e6;
  st.lat = st.latN ? st.latSum / st.latN : null;
  statsEl.textContent = [
    `${canvas.width}×${canvas.height}  ${streamCfg ? `${streamCfg.codec} ${isFull() ? "4:4:4" : "4:2:0"}` : "–"}`,
    `Screen   ${screenIdx + 1}/${screenInfo ? screenInfo.count : "–"}  ${screenInfo ? (screenInfo.mode === "virtual" ? `virtual, ${screenInfo.scale || 100} %` : "physical") : ""}`,
    `fps      ${st.fps}`,
    `Bitrate  ${st.mbit.toFixed(1)} Mbit/s${netPercent < 100 ? `  (network: ${netPercent} %)` : ""}`,
    `Latency  ${st.lat === null ? "–" : st.lat.toFixed(1) + " ms"}  (server→display)`,
    `RTT      ${rttMs === null ? "–" : rttMs.toFixed(1) + " ms"}`,
    `Receive  max gap ${st.maxGap.toFixed(0)} ms, >40 ms: ${st.gaps40}`,
    `Decoder  Ø ${st.decN ? (st.decSum / st.decN).toFixed(1) : "–"} ms, max ${st.decMax.toFixed(0)} ms`,
    `Queue    ${decoder ? decoder.decodeQueueSize : 0}`,
    `Connect  ${connectMs === null ? "–" : Math.round(connectMs) + " ms"}`,
    ...(audio.state() === "on" ? [audioLine()] : []),
    `IDR/Err  ${st.idr}/${st.decErr}`,
    ...(meas.on ? [
      lastMeasReport
        ? `G2G      p50 ${lastMeasReport.p50} ms, p95 ${lastMeasReport.p95} ms, max ${lastMeasReport.max} ms (${lastMeasReport.n} pictures)`
        : `G2G      measuring… (${meas.samples.length} pictures, ${meas.misses} without timestamp)`,
      `         + the client's display (~1 refresh)`,
    ] : []),
  ].join("\n");
  updateSettingsNow();
  updateQuality();
  if (meas.on && ++meas.secs % 5 === 0 && meas.samples.length) {
    lastMeasReport = measureSummary();
    send({ type: "report", text: JSON.stringify(lastMeasReport) });
  }
  st.frames = st.bytes = st.latSum = st.latN = 0;
  st.maxGap = st.netGap = st.gaps40 = st.decSum = st.decN = st.decMax = 0;
  waitSince ||= performance.now();
  send({ type: "ping", t: nowUs(), rtt: baseRttMs() });
}

function toggleStats() {
  statsEl.hidden = !statsEl.hidden;
  $("btn-stats").setAttribute("aria-pressed", String(!statsEl.hidden));
}

// Safari on the iPad only knows the webkit names, the iPhone has no full screen for pages: there the button goes,
// the web app on the home screen fills the screen anyway.
const fsElement = () => document.fullscreenElement || document.webkitFullscreenElement || null;
const fsSupported = !!(document.fullscreenEnabled || document.webkitFullscreenEnabled);
if (!fsSupported) $("btn-fullscreen").hidden = true;
function toggleFullscreen() {
  const d = document, el = d.documentElement;
  if (fsElement()) (d.exitFullscreen || d.webkitExitFullscreen).call(d);
  else (el.requestFullscreen || el.webkitRequestFullscreen).call(el);
}

function onFullscreen() {
  const fs = !!fsElement();
  document.body.classList.toggle("fullscreen", fs);
  $("bar").classList.remove("open");
  // In full screen also pass Win, Esc, Ctrl+W and so on to Windows (only Chromium browsers).
  if (navigator.keyboard && navigator.keyboard.lock) {
    if (fs) navigator.keyboard.lock().catch(() => {});
    else navigator.keyboard.unlock();
  }
}
document.addEventListener("fullscreenchange", onFullscreen);
document.addEventListener("webkitfullscreenchange", onFullscreen);

let toastTimer = 0;
function toast(text, ms) { // ms = 0: stays until the next message
  clearTimeout(toastTimer);
  $("toast").textContent = text;
  $("toast").hidden = false;
  if (ms) toastTimer = setTimeout(() => { $("toast").hidden = true; }, ms);
}

let remoteFiles = null; // files copied in Windows
function onFiles(f) {
  remoteFiles = f;
  const b = $("btn-files");
  b.disabled = !f;
  b.title = !f ? "Download files: copy them in Windows first"
    : f.count === 1 ? `Download ${f.name}` : `Download ${f.count} files as ZIP`;
}
$("btn-files").addEventListener("click", () => {
  if (!remoteFiles) return;
  const a = document.createElement("a");
  a.href = `files?seq=${remoteFiles.seq}`;
  a.download = "";
  a.click();
});

const AUDIO_TITLE = {
  off: "Turn on sound", on: "Turn off sound",
  other: "Sound is playing in another winstream window", gesture: "Sound starts with the next click",
};
function onAudio(state) {
  const b = $("btn-audio");
  b.setAttribute("aria-pressed", String(state !== "off"));
  b.title = AUDIO_TITLE[state];
}
const audio = setupAudio({ send, isOpen: () => !!ws && ws.readyState === WebSocket.OPEN, onChange: onAudio });
$("btn-audio").disabled = !audioSupported();
$("btn-audio").addEventListener("click", () => audio.toggle());
onAudio(audio.state());

const mic = setupMic({
  getSocket: () => ws, send, toast,
  onChange: (on) => {
    $("btn-mic").setAttribute("aria-pressed", String(on));
    $("btn-mic").title = on ? "Turn off microphone" : "Turn on microphone";
  },
});
$("btn-mic").addEventListener("click", () => mic.toggle());

const clipboard = setupClipboard({ send, toast, onFiles });

// Drag files into the window. Without preventDefault the browser would open the file and leave winstream.
window.addEventListener("dragover", (e) => {
  e.preventDefault();
  e.dataTransfer.dropEffect = e.dataTransfer.types.includes("Files") ? "copy" : "none";
});
window.addEventListener("drop", (e) => {
  e.preventDefault();
  const files = [...e.dataTransfer.files];
  if (files.length && !guest) clipboard.dropFiles(files);
});
const manage = setupManage({ panel: $("manage"), button: $("btn-manage"), toast, screen: () => screenIdx });
$("btn-manage").addEventListener("click", () => { toggleSettings(false); closeMenus(); });
$("btn-reconnect").addEventListener("click", () => { showMessage(""); retryMs = 500; connect(); });
const input = setupInput({
  fullSize,
  onPaste: clipboard.toServer,
  canvas,
  kbd: $("kbd"),
  send,
  buffered: () => (ws ? ws.bufferedAmount : Infinity),
  isLive: () => !guest && connectMs !== null && ws !== null && ws.readyState === WebSocket.OPEN,
  touchMode: () => prefs.touch,
});

// Buttons do not take the focus, so that Space and Enter reach the remote desktop.
for (const b of document.querySelectorAll("#bar button")) b.addEventListener("mousedown", (e) => e.preventDefault());
$("btn-stats").addEventListener("click", toggleStats);
$("btn-fullscreen").addEventListener("click", toggleFullscreen);
$("btn-lock").addEventListener("click", () => input.togglePointerLock());
$("btn-win").addEventListener("click", () => input.sendKeys("MetaLeft"));
$("btn-monitors").addEventListener("click", () => {
  const on = screenInfo.mode !== "physical";
  $("btn-monitors").disabled = true; // until the server reports the new state
  setStatus("connecting", on ? "Turning monitors on…" : "Turning monitors off…");
  send({ type: "monitors", down: on });
});
$("btn-gather").addEventListener("click", () => send({ type: "gather" }));
$("btn-home").addEventListener("click", () => { location.href = "/"; });
$("btn-clip").addEventListener("click", async () => {
  const b = $("btn-clip");
  let ok = true;
  try { await clipboard.pull(); } catch { ok = false; }
  b.dataset.result = ok ? "ok" : "error";
  setTimeout(() => delete b.dataset.result, 1200);
  canvas.focus();
});
$("btn-switch").addEventListener("click", switchScreen);
$("btn-screen").addEventListener("click", openNextScreen);
$("zoom").value = String(zoom);
if (!$("zoom").value) $("zoom").value = String(zoom = 100);
$("zoom").addEventListener("change", (e) => {
  zoom = parseInt(e.target.value, 10);
  localStorage.setItem(zoomKey, String(zoom));
  sendSize(false);
  canvas.focus(); // the keyboard belongs to the remote desktop again
});
$("btn-kbd").addEventListener("click", () => input.toggleKeyboard());
// Touch: trackpad (the finger moves the pointer) or direct (the finger is the pointer, dragging presses the button).
function showTouchMode() {
  const b = $("btn-touch"), pad = prefs.touch === "trackpad";
  b.setAttribute("aria-pressed", String(pad));
  b.title = pad ? "Touch works like a trackpad. Tap for direct touch" : "Touch works directly on the picture. Tap for trackpad";
}
showTouchMode();
$("btn-touch").addEventListener("click", () => {
  prefs.touch = prefs.touch === "trackpad" ? "direct" : "trackpad";
  localStorage.setItem(PREFS_KEY, JSON.stringify(prefs));
  showTouchMode();
  toast(prefs.touch === "trackpad" ? "Trackpad: one finger moves the pointer, tap clicks" : "Direct touch: tap where you want to click");
});
$("btn-measure").addEventListener("click", () => setMeasure(!meas.on));
// ?measure=1 starts the measurement automatically (for scripts/measure.ps1 with a headless browser).
const autoMeasure = new URLSearchParams(location.search).get("measure") === "1";
// Touch devices: show the keyboard button, pointer lock makes no sense there.
if (matchMedia("(pointer: coarse)").matches) document.body.classList.add("touch");
updateScreenUi();
// Settings panel: changes apply at once.
function updateSettingsUi() {
  $("set-color").value = prefs.color;
  $("set-mbit").value = String(prefs.mbit);
  $("set-fps").value = String(prefs.fps);
  $("set-fit").value = prefs.fit;
  $("set-cursor").value = prefs.cursor;
  $("set-color").disabled = !fullSupported;
  $("set-note").textContent = !fullSupported ? "This browser cannot decode full colour resolution."
    : prefs.color === "auto" && fullPaused() ? "Full colour resolution is paused: the browser could not keep up. “Full” forces it." : "";
}
function updateSettingsNow() {
  if ($("settings").hidden || !canvas.width) return;
  const r = canvas.getBoundingClientRect();
  const zoomed = Math.round(Math.min(r.width / canvas.width, r.height / canvas.height) * (window.devicePixelRatio || 1) * 100);
  $("set-now").textContent = (netPercent < 100 ? `Network too slow: bitrate lowered to ${netPercent} %\n` : "") + `${canvas.width}×${canvas.height}, ${isFull() ? "4:4:4" : "4:2:0"}, ${st.fps} fps, ${st.mbit.toFixed(1)} Mbit/s`
    + (Math.abs(zoomed - 100) > 1 ? `\nscaled to ${zoomed} % in the window, so a little softer` : "\n1:1, not scaled");
}
function toggleSettings(open) {
  if (open) { manage.close(); closeMenus(); }
  $("settings").hidden = !open;
  $("btn-settings").setAttribute("aria-pressed", String(open));
  updateSettingsUi();
}
$("btn-settings").addEventListener("click", () => toggleSettings($("settings").hidden));
canvas.addEventListener("pointerdown", () => { toggleSettings(false); manage.close(); closeMenus(); });

// Small menus: key combinations and screenshot.
const MENUS = [["btn-keys", "keys"], ["btn-shot", "shot"]];
function closeMenus(except) {
  for (const [b, m] of MENUS) {
    if (m === except) continue;
    $(m).hidden = true;
    $(b).setAttribute("aria-pressed", "false");
  }
}
for (const [b, m] of MENUS) {
  $(b).addEventListener("click", () => {
    const open = $(m).hidden;
    closeMenus(m);
    if (open) { toggleSettings(false); manage.close(); }
    $(m).hidden = !open;
    $(b).setAttribute("aria-pressed", String(open));
  });
  $(m).addEventListener("mousedown", (e) => e.preventDefault()); // the keyboard stays with the remote desktop
  $(m).addEventListener("click", (e) => { if (e.target.closest("button")) closeMenus(); });
}
for (const b of document.querySelectorAll("#keys button[data-keys]")) {
  b.addEventListener("click", () => {
    input.sendKeys(...b.dataset.keys.split(" "));
    canvas.focus();
  });
}

// Windows ignores an injected Win+L, so the server locks with LockWorkStation.
$("key-lock").addEventListener("click", () => {
  input.reset();
  send({ type: "lockws" });
  canvas.focus();
});

// The picture as the decoder delivered it, so in full resolution regardless of the window size.
function takeShot() {
  if (connectMs === null) throw new Error("There is no picture yet");
  return new Promise((ok, no) => canvas.toBlob((b) => (b ? ok(b) : no(new Error("The browser could not create the image"))), "image/png"));
}
$("shot-save").addEventListener("click", async () => {
  try {
    const url = URL.createObjectURL(await takeShot());
    const a = document.createElement("a");
    a.href = url;
    const d = new Date();
    a.download = `winstream-${new Date(d - d.getTimezoneOffset() * 60000).toISOString().slice(0, 19).replace("T", "_").replaceAll(":", "-")}.png`;
    a.click();
    setTimeout(() => URL.revokeObjectURL(url), 10000);
  } catch (e) { toast(`Screenshot failed: ${e.message}`, 6000); }
});
$("shot-copy").addEventListener("click", async () => {
  try {
    // A promise as content: the click still counts as the user's permission when the image is ready.
    await navigator.clipboard.write([new ClipboardItem({ "image/png": takeShot() })]);
    toast(`Screenshot copied (${canvas.width}×${canvas.height})`, 3000);
  } catch (e) { toast(`Screenshot not copied: ${e.message}`, 6000); }
});
for (const id of ["set-color", "set-mbit", "set-fps", "set-cursor"]) {
  $(id).addEventListener("change", () => {
    prefs.color = $("set-color").value;
    prefs.mbit = +$("set-mbit").value;
    prefs.fps = +$("set-fps").value;
    prefs.cursor = $("set-cursor").value;
    cursor.setDirect(prefs.cursor === "direct");
    if (id === "set-color") localStorage.removeItem(NO_FULL_KEY); // chosen again: new attempt
    localStorage.setItem(PREFS_KEY, JSON.stringify(prefs));
    sendPrefs("changed");
    updateSettingsUi();
    canvas.focus(); // the keyboard belongs to the remote desktop again
  });
}
$("set-fit").addEventListener("change", () => {
  prefs.fit = $("set-fit").value;
  localStorage.setItem(PREFS_KEY, JSON.stringify(prefs));
  layoutCanvas();
  updateSettingsNow();
  canvas.focus();
});
// Changed in another window of this browser.
window.addEventListener("storage", (e) => {
  if (e.key !== PREFS_KEY) return;
  const before = JSON.stringify(serverPrefs());
  loadPrefs();
  cursor.setDirect(prefs.cursor === "direct");
  if (JSON.stringify(serverPrefs()) !== before) sendPrefs("other window");
  layoutCanvas();
  updateSettingsUi();
});

setupDock($("bar"), $("handle"));
// A click into the picture closes the side menu again.
canvas.addEventListener("mousedown", () => $("bar").classList.remove("open"));

if (!window.isSecureContext) {
  setStatus("error", "No secure context");
  showMessage("WebCodecs needs HTTPS (or localhost). Please open this page with https://.");
} else if (!("VideoDecoder" in window)) {
  setStatus("error", "WebCodecs missing");
  showMessage("This browser does not support WebCodecs (VideoDecoder). Please use a current version of Chrome, Edge or Firefox.");
} else {
  updateFollow();
  detectFullColor().then(connect);
  setInterval(updateStats, 1000);
}
window.winstreamStarted();
