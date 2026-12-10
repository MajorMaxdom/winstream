// winstream-Client: WebSocket -> WebCodecs VideoDecoder -> Canvas, Eingabe zurück per JSON.
// Protokoll: siehe docs/protokoll.md
import { setupInput } from "./input.js";
import { setupClipboard } from "./clipboard.js";
import { setupCursor } from "./cursor.js";
import { setupManage } from "./manage.js";
import { setupAudio, audioSupported } from "./audio.js";
import { setupMic } from "./mic.js";

const MSG_VIDEO = 1, MSG_AUDIO = 2;
const FLAG_KEY = 1;
const HEADER = 14;
const BACKLOG_LIMIT = 30; // Frames in der Decoder-Warteschlange (~0,5 s)
const CLOSE_MODE = 4001; // wie closeMode im Server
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
let waitSince = 0; // so lange warten wir schon auf ein Lebenszeichen des Servers (0 = gerade eines bekommen)
let connectStart = 0;
let connectMs = null;
let clockOffsetUs = null; // Serverzeit - lokale Zeit
let rttMs = null;
let serverVersion = null;
let guest = false; // opened through a view-only link

// Bildschirm dieses Fensters (?screen=N, 0 = Hauptbildschirm) und was der Server dazu meldet.
const homeIdx = Math.max(0, parseInt(new URLSearchParams(location.search).get("screen") || "0", 10) || 0);
let screenIdx = homeIdx; // der Button "anderer Monitor" wechselt nur dieses Fenster, siehe switchScreen
let screenInfo = null;
let netPercent = 100; // Anteil der Bitrate, vom Server bei langsamem Netz gesenkt
let sentSize = null;
let resizeTimer = null;
const RESIZE_DELAY = 1000; // erst nachführen, wenn die Fenstergröße 1 s stabil ist (jede Änderung kostet ~0,7 s Standbild)

// Einstellungen, gemerkt pro Browser (nicht pro Fenster). Bitrate und Bildrate: 0 = Standard des Servers.
const PREFS_KEY = "winstream.settings";
const prefs = { color: "auto", mbit: 0, fps: 0, fit: "fit", cursor: "direct" };
function loadPrefs() {
  try { Object.assign(prefs, JSON.parse(localStorage.getItem(PREFS_KEY) || "{}")); } catch { /* Standard */ }
}
loadPrefs();

// Volle Farbauflösung (H.264 4:4:4) hält farbigen Text scharf, geht im Browser aber nur per Software. Kommt er
// nicht mit, bleibt dieser Browser bei "Automatisch" einen Tag lang bei 4:2:0.
const FULL_CODEC = "avc1.f40032", NO_FULL_KEY = "winstream.no444", NO_FULL_MS = 24 * 3600 * 1000;
let fullSupported = false;
async function detectFullColor() {
  try {
    const s = await VideoDecoder.isConfigSupported({ codec: FULL_CODEC, optimizeForLatency: true, codedWidth: 1920, codedHeight: 1200 });
    fullSupported = !!s.supported;
  } catch { /* dann 4:2:0 */ }
}
const fullPaused = () => Date.now() - (+localStorage.getItem(NO_FULL_KEY) || 0) < NO_FULL_MS;
const isFull = () => !!streamCfg && streamCfg.codec.startsWith("avc1.f4");
function serverPrefs() {
  const full = fullSupported && (prefs.color === "full" || (prefs.color === "auto" && !fullPaused()));
  return { full, mbit: prefs.mbit, fps: prefs.fps, cursor: prefs.cursor === "direct" };
}
// Der Server startet den Encoder neu, wenn sich etwas ändert; ein Keyframe kommt damit von selbst.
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
  // Diagnose: Lücken beim Empfang (Netz) und Zeit vom Empfang bis zur Ausgabe (Decoder)
  maxGap: 0, gaps40: 0, decSum: 0, decN: 0, decMax: 0,
};
let lastArrival = 0;
const pings = []; // {rtt, offset} in µs
const arrivals = new Map(); // Frame-Zeitstempel -> Empfangszeit

const nowUs = () => (performance.timeOrigin + performance.now()) * 1000;

function setStatus(state, text) {
  $("status").dataset.state = state;
  $("status-text").textContent = text;
}

function showMessage(text, reconnect = false) {
  $("message-text").textContent = text;
  $("btn-reconnect").hidden = !reconnect;
  $("message").hidden = !text;
}

function send(obj) {
  if (ws && ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify(obj));
}

// Größe der Bildfläche in CSS-Pixeln plus Pixeldichte. Der Server rendert in Display-Pixeln und stellt die
// Windows-Skalierung passend ein: Text bleibt auf Retina-Displays und Handys scharf und gleich groß.
const fixedSize = (new URLSearchParams(location.search).get("size") || "").match(/^(\d+)x(\d+)$/);
const zoomKey = `winstream.zoom.${homeIdx}`; // pro Bildschirm gemerkt
let zoom = parseInt(localStorage.getItem(zoomKey) || "100", 10) || 100;
function viewSize() {
  // ?size=1920x1080 erzwingt eine Größe (Messungen mit genau 1080p).
  if (fixedSize) return { w: +fixedSize[1], h: +fixedSize[2], dpr: 1, zoom: 100 };
  const s = $("stage");
  return { w: Math.round(s.clientWidth), h: Math.round(s.clientHeight), dpr: window.devicePixelRatio || 1, zoom };
}

function sendSize(force) {
  // Solange die Bildschirmtastatur des Handys offen ist, schrumpft das Fenster nur scheinbar.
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
// Fenster auf einen Monitor mit anderer Pixeldichte geschoben (löst nicht immer resize aus).
(function watchDpr() {
  matchMedia(`(resolution: ${window.devicePixelRatio || 1}dppx)`).addEventListener("change", () => {
    scheduleSize();
    watchDpr();
  }, { once: true });
})();

function screenLabel() {
  return `Bildschirm ${screenIdx + 1}`;
}

function updateScreenUi() {
  const count = screenInfo ? screenInfo.count : 1;
  document.title = count > 1 || screenIdx > 0 ? `winstream – ${screenLabel()}` : "winstream";
  $("zoom").disabled = !screenInfo || screenInfo.mode !== "virtual"; // echte Monitore bleiben unverändert
  const on = !!screenInfo && screenInfo.mode === "physical";
  const mon = $("btn-monitors");
  mon.disabled = !screenInfo || !screenInfo.power;
  mon.setAttribute("aria-pressed", String(on));
  mon.title = on ? "Monitore am Server ausschalten" : "Monitore am Server einschalten";
  const sw = $("btn-switch");
  sw.disabled = !on || count < 2;
  sw.title = sw.disabled
    ? "Anderen Monitor anzeigen (nur bei eingeschalteten Monitoren)"
    : `Monitor ${((screenIdx + 1) % count) + 1} in diesem Fenster anzeigen`;
  const b = $("btn-screen");
  b.disabled = count < 2;
  b.title = count < 2
    ? "Kein weiterer Bildschirm verfügbar"
    : `Bildschirm ${((screenIdx + 1) % count) + 1} in neuem Fenster öffnen`;
}

// Zeigt in diesem Fenster den nächsten physischen Monitor. Virtuelle entstehen erst mit ihrem Fenster und
// verschwinden ohne es, dort gibt es nichts umzuschalten.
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

// Diagnose fürs Server-Log: Wie schnell dekodiert dieser Browser, und mit welcher Hardware?
async function reportOverload() {
  const r = {
    kind: "überlastet", w: canvas.width, h: canvas.height, outFrames: st.frames, queue: decoder.decodeQueueSize,
    decMs: st.decN ? Math.round(st.decSum / st.decN) : null, hidden: document.hidden, hwDecode: null, ua: navigator.userAgent.slice(0, 120),
  };
  try {
    const s = await VideoDecoder.isConfigSupported({ codec: streamCfg.codec, hardwareAcceleration: "prefer-hardware", codedWidth: r.w, codedHeight: r.h });
    r.hwDecode = s.supported;
  } catch { /* nur Diagnose */ }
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

// ---- Latenzmessung (Etappe 3) ----
// Der Server blendet oben links einen Strichcode mit seiner Uhrzeit ein (winmgmt/clock_windows.go).
// Gelesen wird er aus dem dekodierten Bild, direkt nachdem es aufs Canvas gezeichnet wurde. Die Differenz
// zur synchronisierten Serverzeit ist die Latenz vom Bildschirm des Servers bis zum Canvas
// (ohne die Ausgabe auf den Bildschirm des Clients, die noch etwa eine Bildwiederholung dazulegt).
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
  if (lum(0) < 160 || lum(1) > 96) return null; // Erkennungsmuster fehlt
  let v = 0;
  for (let i = 2; i < CLOCK_CELLS; i++) v = (v * 2) + (lum(i) > 128 ? 1 : 0);
  return v; // Server-UnixMilli mod 2^32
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
    dec50: dec.length ? +pct(dec, 0.5).toFixed(1) : null, dec95: dec.length ? +pct(dec, 0.95).toFixed(1) : null, // Ankunft bis Bild fertig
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

// Größe des Windows-Bildschirms. Bei sehr langsamem Netz kommt das Bild kleiner an und wird hier wieder vergrößert.
function fullSize() {
  return screenInfo && screenInfo.w > canvas.width ? screenInfo : { w: canvas.width, h: canvas.height };
}

// 1:1: Ein Bildpixel belegt genau einen Displaypixel, dadurch bleibt Text scharf. Passt das Bild so nicht ins Fenster,
// wird es wie sonst eingepasst (style.css).
function layoutCanvas() {
  const s = $("stage"), dpr = window.devicePixelRatio || 1, c = canvas.style;
  const size = fullSize(), w = size.w / dpr, h = size.h / dpr;
  const exact = prefs.fit === "exact" && connectMs !== null && w <= s.clientWidth + 1 && h <= s.clientHeight + 1;
  const mid = (free) => `${Math.max(0, Math.floor((free * dpr) / 2) / dpr)}px`; // auf ganze Displaypixel
  c.inset = exact ? `${mid(s.clientHeight - h)} auto auto ${mid(s.clientWidth - w)}` : "";
  c.width = exact ? `${w}px` : "";
  c.height = exact ? `${h}px` : "";
  cursor.layout();
}
const cursor = setupCursor({ canvas, overlay: $("cursor"), fullSize, send });
cursor.setDirect(prefs.cursor === "direct");
// Bei gefangener Maus und nach einer Berührung gibt es keinen eigenen Zeiger.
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
    // Server-Empfang des Frames bis Anzeige im Browser (ohne Capture/Encode).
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
    setStatus("live", screenInfo && screenInfo.count > 1 ? `Live · ${screenLabel()}` : "Live");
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
        fullSupported = false; // angeblich möglich, scheitert aber: auch bei "Voll" nicht weiter versuchen
        pauseFullColor(`Decoderfehler: ${e.message}`.slice(0, 200));
      }
      if (streamCfg) configure(streamCfg, true);
      requestIdr("Decoderfehler");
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
    if (gap > 40) st.gaps40++;
  }
  lastArrival = now;
  if (waitKey && !key) return;
  if (!key && decoder.decodeQueueSize > BACKLOG_LIMIT) {
    // Decoder kommt dauerhaft nicht hinterher: verwerfen statt Latenz aufbauen.
    // Kurze Bündel (Netz-Jitter) bauen sich von selbst ab und dürfen keinen IDR auslösen,
    // denn der kostet ~350 ms Standbild.
    if (document.hidden) { // Browser bremsen Tabs im Hintergrund: kein Grund, die Bildrate dauerhaft zu senken
      setPaused(true);
      return;
    }
    reportOverload();
    if (isFull() && prefs.color === "auto") pauseFullColor("Decoder-Rückstau");
    else requestIdr("Decoder-Rückstau");
    return;
  }
  waitKey = false;
  const ts = Number(dv.getBigUint64(2));
  arrivals.set(ts, now);
  if (arrivals.size > 500) arrivals.clear(); // Schutz, falls der Decoder Frames verschluckt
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
    // Neue Serverversion seit dem Laden der Seite: neu laden, damit Client und Server zusammenpassen.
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
  } else if (m.type === "screen") {
    screenInfo = m;
    updateScreenUi();
    if (connectMs !== null) setStatus("live", m.count > 1 ? `Live · ${screenLabel()}` : "Live");
  } else if (m.type === "cursor") {
    cursor.onShape(m);
  } else if (m.type === "cpos") {
    cursor.onPos(m);
  } else if (m.type === "net") {
    netPercent = m.percent;
  } else if (m.type === "clip") {
    clipboard.onServer(m);
  } else if (m.type === "error") {
    setStatus("error", "Fehler");
    showMessage(m.text);
  } else if (m.type === "pong") {
    const now = nowUs();
    const rtt = now - m.t;
    const offset = m.server - (m.t + rtt / 2);
    // Die Messung mit der kürzesten Laufzeit ist am genauesten (am wenigsten Warteschlange, am
    // symmetrischsten). Deshalb gilt der Versatz des schnellsten Pings der letzten 20.
    pings.push({ rtt, offset });
    if (pings.length > 20) pings.shift();
    clockOffsetUs = pings.reduce((a, b) => (b.rtt < a.rtt ? b : a)).offset;
    rttMs = rtt / 1000;
  }
}

// Gibt die Verbindung auf, ohne auf den Server zu warten: close() allein meldet sich bei totem Netz erst nach Minuten.
function dropSocket() {
  const old = ws;
  ws = null;
  if (!old) return;
  old.onopen = old.onmessage = old.onclose = null;
  old.close();
}

// Der Server schickt ständig Bilder und beantwortet jede Sekunde einen Ping. Schweigt er, ist die Verbindung tot
// (WLAN weg, Rechner aus dem Standby, VM hart neu gestartet), auch wenn der Browser sie noch für offen hält.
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
    setStatus("error", "Disconnected");
    showMessage(reason || "Disconnected", true);
    return;
  }
  // Monitore aus- oder eingeschaltet: Jedes Fenster beginnt wieder mit seinem eigenen Bildschirm.
  if (code === CLOSE_MODE) screenIdx = homeIdx;
  // Anmeldung abgelaufen oder Passwort geändert: neu laden, der Server leitet zur Anmeldung.
  fetch("app.js", { method: "HEAD", cache: "no-store" })
    .then((r) => { if (r.status === 401) location.reload(); }).catch(() => {});
  setStatus("error", "Getrennt, neuer Versuch…");
  clearTimeout(retryTimer);
  retryTimer = setTimeout(connect, retryMs);
  retryMs = Math.min(retryMs * 2, 5000);
}

// Netz wieder da oder Fenster wieder im Blick: nicht auf den nächsten Versuch warten.
function retryNow() {
  checkAlive();
  if (ws || !retryTimer) return;
  clearTimeout(retryTimer);
  connect();
}
window.addEventListener("online", retryNow);

// Sieht niemand hin (Tab im Hintergrund, Fenster minimiert), schickt der Server nach kurzer Zeit keine Bilder mehr, nur
// noch Ton. Beim Zurückkehren startet der Encoder neu (rund eine halbe Sekunde), deshalb nicht bei jedem kurzen Tabwechsel.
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

function connect() {
  retryTimer = 0;
  waitSince = performance.now();
  setStatus("connecting", "Verbinde…");
  connectStart = performance.now();
  connectMs = null;
  streamCfg = null;
  const proto = location.protocol === "https:" ? "wss:" : "ws:";
  ws = new WebSocket(`${proto}//${location.host}/ws?screen=${screenIdx}`);
  ws.binaryType = "arraybuffer";
  ws.onopen = () => {
    retryMs = 500;
    setStatus("connecting", "Warte auf Bild…");
    send({ type: "ping", t: nowUs() });
    sendSize(true); // meldet den Bildschirm an; virtuelle Monitore entstehen in dieser Größe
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

// Alter des gerade hörbaren Tons, zum Vergleich mit der Latenz des Bildes.
function audioLine() {
  const a = audio.stats;
  const age = a.ts === null || clockOffsetUs === null ? "–" : `${((performance.timeOrigin + a.at) + (clockOffsetUs - a.ts) / 1000 + a.outputMs).toFixed(0)} ms`;
  return `Ton      Alter ${age}, Puffer ${(a.buffered * 1000).toFixed(0)}/${(a.target * 1000).toFixed(0)} ms, Aussetzer ${a.underruns}`;
}

function updateStats() {
  checkAlive();
  st.fps = st.frames;
  st.mbit = (st.bytes * 8) / 1e6;
  st.lat = st.latN ? st.latSum / st.latN : null;
  statsEl.textContent = [
    `${canvas.width}×${canvas.height}  ${streamCfg ? `${streamCfg.codec} ${isFull() ? "4:4:4" : "4:2:0"}` : "–"}`,
    `Schirm   ${screenIdx + 1}/${screenInfo ? screenInfo.count : "–"}  ${screenInfo ? (screenInfo.mode === "virtual" ? `virtuell, ${screenInfo.scale || 100} %` : "physisch") : ""}`,
    `fps      ${st.fps}`,
    `Bitrate  ${st.mbit.toFixed(1)} Mbit/s${netPercent < 100 ? `  (Netz: ${netPercent} %)` : ""}`,
    `Latenz   ${st.lat === null ? "–" : st.lat.toFixed(1) + " ms"}  (Server→Anzeige)`,
    `RTT      ${rttMs === null ? "–" : rttMs.toFixed(1) + " ms"}`,
    `Empfang  max Lücke ${st.maxGap.toFixed(0)} ms, >40 ms: ${st.gaps40}`,
    `Decoder  Ø ${st.decN ? (st.decSum / st.decN).toFixed(1) : "–"} ms, max ${st.decMax.toFixed(0)} ms`,
    `Queue    ${decoder ? decoder.decodeQueueSize : 0}`,
    `Aufbau   ${connectMs === null ? "–" : Math.round(connectMs) + " ms"}`,
    ...(audio.state() === "on" ? [audioLine()] : []),
    `IDR/Err  ${st.idr}/${st.decErr}`,
    ...(meas.on ? [
      lastMeasReport
        ? `G2G      p50 ${lastMeasReport.p50} ms, p95 ${lastMeasReport.p95} ms, max ${lastMeasReport.max} ms (${lastMeasReport.n} Bilder)`
        : `G2G      messe… (${meas.samples.length} Bilder, ${meas.misses} ohne Zeitstempel)`,
      `         + Bildausgabe des Clients (~1 Bildwiederholung)`,
    ] : []),
  ].join("\n");
  updateSettingsNow();
  if (meas.on && ++meas.secs % 5 === 0 && meas.samples.length) {
    lastMeasReport = measureSummary();
    send({ type: "report", text: JSON.stringify(lastMeasReport) });
  }
  st.frames = st.bytes = st.latSum = st.latN = 0;
  st.maxGap = st.gaps40 = st.decSum = st.decN = st.decMax = 0;
  waitSince ||= performance.now();
  send({ type: "ping", t: nowUs() });
}

function toggleStats() {
  statsEl.hidden = !statsEl.hidden;
  $("btn-stats").setAttribute("aria-pressed", String(!statsEl.hidden));
}

function toggleFullscreen() {
  if (document.fullscreenElement) document.exitFullscreen();
  else document.documentElement.requestFullscreen();
}

document.addEventListener("fullscreenchange", () => {
  const fs = !!document.fullscreenElement;
  document.body.classList.toggle("fullscreen", fs);
  $("bar").classList.remove("open");
  // Im Vollbild auch Win, Esc, Strg+W usw. an Windows weitergeben (nur Chromium-Browser).
  if (navigator.keyboard && navigator.keyboard.lock) {
    if (fs) navigator.keyboard.lock().catch(() => {});
    else navigator.keyboard.unlock();
  }
});

let toastTimer = 0;
function toast(text, ms) { // ms = 0: bleibt bis zur nächsten Meldung
  clearTimeout(toastTimer);
  $("toast").textContent = text;
  $("toast").hidden = false;
  if (ms) toastTimer = setTimeout(() => { $("toast").hidden = true; }, ms);
}

let remoteFiles = null; // in Windows kopierte Dateien
function onFiles(f) {
  remoteFiles = f;
  const b = $("btn-files");
  b.disabled = !f;
  b.title = !f ? "Dateien herunterladen: erst in Windows kopieren"
    : f.count === 1 ? `${f.name} herunterladen` : `${f.count} Dateien als ZIP herunterladen`;
}
$("btn-files").addEventListener("click", () => {
  if (!remoteFiles) return;
  const a = document.createElement("a");
  a.href = `files?seq=${remoteFiles.seq}`;
  a.download = "";
  a.click();
});

const AUDIO_TITLE = {
  off: "Ton einschalten", on: "Ton ausschalten",
  other: "Ton läuft in einem anderen winstream-Fenster", gesture: "Ton startet mit dem nächsten Klick",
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

// Dateien ins Fenster ziehen. Ohne preventDefault würde der Browser die Datei öffnen und winstream verlassen.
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
$("btn-manage").addEventListener("click", () => toggleSettings(false));
$("btn-reconnect").addEventListener("click", () => { showMessage(""); retryMs = 500; connect(); });
const input = setupInput({
  fullSize,
  onPaste: clipboard.toServer,
  canvas,
  kbd: $("kbd"),
  send,
  buffered: () => (ws ? ws.bufferedAmount : Infinity),
  isLive: () => !guest && connectMs !== null && ws !== null && ws.readyState === WebSocket.OPEN,
});

// Buttons nehmen keinen Fokus, damit Leertaste/Enter beim Remote-Desktop landen.
for (const b of document.querySelectorAll("#bar button")) b.addEventListener("mousedown", (e) => e.preventDefault());
$("btn-stats").addEventListener("click", toggleStats);
$("btn-fullscreen").addEventListener("click", toggleFullscreen);
$("btn-lock").addEventListener("click", () => input.togglePointerLock());
$("btn-cad").addEventListener("click", () => input.sendTaskManager());
$("btn-win").addEventListener("click", () => input.sendWinKey());
$("btn-monitors").addEventListener("click", () => {
  const on = screenInfo.mode !== "physical";
  $("btn-monitors").disabled = true; // bis der Server den neuen Zustand meldet
  setStatus("connecting", on ? "Schalte Monitore ein…" : "Schalte Monitore aus…");
  send({ type: "monitors", down: on });
});
$("btn-gather").addEventListener("click", () => send({ type: "gather" }));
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
  canvas.focus(); // Tastatur gehört wieder dem Remote-Desktop
});
$("btn-kbd").addEventListener("click", () => input.toggleKeyboard());
$("btn-measure").addEventListener("click", () => setMeasure(!meas.on));
// ?measure=1 startet die Messung automatisch (für scripts/measure.ps1 mit Headless-Browser).
const autoMeasure = new URLSearchParams(location.search).get("measure") === "1";
// Touch-Geräte: Tastatur-Button zeigen, Pointer Lock ist dort sinnlos.
if (matchMedia("(pointer: coarse)").matches) document.body.classList.add("touch");
updateScreenUi();
// Einstellungsfenster: Änderungen gelten sofort.
function updateSettingsUi() {
  $("set-color").value = prefs.color;
  $("set-mbit").value = String(prefs.mbit);
  $("set-fps").value = String(prefs.fps);
  $("set-fit").value = prefs.fit;
  $("set-cursor").value = prefs.cursor;
  $("set-color").disabled = !fullSupported;
  $("set-note").textContent = !fullSupported ? "Dieser Browser kann keine volle Farbauflösung."
    : prefs.color === "auto" && fullPaused() ? "Volle Farbauflösung pausiert: Der Browser kam nicht mit. „Voll“ erzwingt sie." : "";
}
function updateSettingsNow() {
  if ($("settings").hidden || !canvas.width) return;
  const r = canvas.getBoundingClientRect();
  const zoomed = Math.round(Math.min(r.width / canvas.width, r.height / canvas.height) * (window.devicePixelRatio || 1) * 100);
  $("set-now").textContent = (netPercent < 100 ? `Netz zu langsam: Bitrate auf ${netPercent} % gesenkt\n` : "") + `${canvas.width}×${canvas.height}, ${isFull() ? "4:4:4" : "4:2:0"}, ${st.fps} fps, ${st.mbit.toFixed(1)} Mbit/s`
    + (Math.abs(zoomed - 100) > 1 ? `\nim Fenster auf ${zoomed} % skaliert, dadurch etwas weicher` : "\n1:1, ohne Skalierung");
}
function toggleSettings(open) {
  if (open) manage.close();
  $("settings").hidden = !open;
  $("btn-settings").setAttribute("aria-pressed", String(open));
  updateSettingsUi();
}
$("btn-settings").addEventListener("click", () => toggleSettings($("settings").hidden));
canvas.addEventListener("mousedown", () => { toggleSettings(false); manage.close(); });
for (const id of ["set-color", "set-mbit", "set-fps", "set-cursor"]) {
  $(id).addEventListener("change", () => {
    prefs.color = $("set-color").value;
    prefs.mbit = +$("set-mbit").value;
    prefs.fps = +$("set-fps").value;
    prefs.cursor = $("set-cursor").value;
    cursor.setDirect(prefs.cursor === "direct");
    if (id === "set-color") localStorage.removeItem(NO_FULL_KEY); // neu gewählt: neuer Versuch
    localStorage.setItem(PREFS_KEY, JSON.stringify(prefs));
    sendPrefs("geändert");
    updateSettingsUi();
    canvas.focus(); // Tastatur gehört wieder dem Remote-Desktop
  });
}
$("set-fit").addEventListener("change", () => {
  prefs.fit = $("set-fit").value;
  localStorage.setItem(PREFS_KEY, JSON.stringify(prefs));
  layoutCanvas();
  updateSettingsNow();
  canvas.focus();
});
// In einem anderen Fenster dieses Browsers geändert.
window.addEventListener("storage", (e) => {
  if (e.key !== PREFS_KEY) return;
  const before = JSON.stringify(serverPrefs());
  loadPrefs();
  cursor.setDirect(prefs.cursor === "direct");
  if (JSON.stringify(serverPrefs()) !== before) sendPrefs("anderes Fenster");
  layoutCanvas();
  updateSettingsUi();
});

$("handle").addEventListener("click", () => $("bar").classList.toggle("open"));
// Klick ins Bild klappt das Seitenmenü wieder ein.
canvas.addEventListener("mousedown", () => $("bar").classList.remove("open"));

if (!window.isSecureContext) {
  setStatus("error", "Kein sicherer Kontext");
  showMessage("WebCodecs braucht HTTPS (oder localhost). Bitte die Seite über https:// aufrufen.");
} else if (!("VideoDecoder" in window)) {
  setStatus("error", "WebCodecs fehlt");
  showMessage("Dieser Browser unterstützt WebCodecs (VideoDecoder) nicht. Bitte aktuelles Chrome, Edge oder Firefox verwenden.");
} else {
  updateFollow();
  detectFullColor().then(connect);
  setInterval(updateStats, 1000);
}
