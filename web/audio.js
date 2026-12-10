// Ton aus Windows: Opus -> WebCodecs AudioDecoder -> AudioWorklet. Siehe docs/protokoll.md.
//
// Browser geben Ton erst nach einer Nutzeraktion frei. War der Ton beim letzten Mal an, startet er deshalb mit dem
// ersten Klick oder Tastendruck. Sind mehrere Fenster offen, spielt nur eines (Web Lock), sonst gäbe es ein Echo.
const KEY = "winstream.audio";
const HEADER = 14;
const RATE = 48000;

export const audioSupported = () => "AudioDecoder" in window && "AudioWorkletNode" in window && "locks" in navigator;

export function setupAudio({ send, isOpen, onChange }) {
  let wanted = localStorage.getItem(KEY) === "1";
  let ctx = null, node = null, decoder = null;
  let release = null; // gibt den Web Lock frei; gesetzt, solange dieses Fenster spielt
  let waiting = null; // AbortController, solange ein anderes Fenster spielt
  const stats = { peak: 0, buffered: 0, target: 0, underruns: 0, ts: null, at: 0, outputMs: 0 };

  const active = () => !!release;
  const state = () => (!wanted ? "off" : active() ? "on" : waiting ? "other" : "gesture");

  // Der Decoder zählt Zeitstempel selbst weiter (erster Wert + Dauer). Nach dem Anfangsstau wären sie falsch, deshalb
  // laufen die des Servers hier mit: Opus liefert zu jedem Paket genau eine Ausgabe.
  let times = [];

  function makeDecoder() {
    times = [];
    decoder = new AudioDecoder({
      output: (d) => {
        const n = d.numberOfFrames;
        const ch = [0, 1].map((c) => {
          const a = new Float32Array(n);
          d.copyTo(a, { planeIndex: Math.min(c, d.numberOfChannels - 1), format: "f32-planar" });
          return a;
        });
        const ts = times.shift() ?? d.timestamp;
        d.close();
        if (node) node.port.postMessage({ ch, ts }, ch.map((a) => a.buffer));
      },
      error: (e) => {
        console.error("Ton:", e);
        decoder = null; // beim nächsten Paket neu
      },
    });
    decoder.configure({ codec: "opus", sampleRate: RATE, numberOfChannels: 2 });
  }

  function subscribe() {
    if (isOpen()) send({ type: "audio", down: active() });
  }

  async function start() {
    if (!wanted || active() || waiting) return;
    const abort = waiting = new AbortController();
    onChange(state());
    navigator.locks.request("winstream-audio", { signal: abort.signal }, async () => {
      if (!wanted) return;
      waiting = null;
      const done = new Promise((r) => { release = r; });
      try {
        ctx = new AudioContext({ sampleRate: RATE, latencyHint: "interactive" });
        await ctx.audioWorklet.addModule("audio-worklet.js");
        node = new AudioWorkletNode(ctx, "winstream-player", { numberOfInputs: 0, outputChannelCount: [2] });
        node.port.onmessage = (e) => Object.assign(stats, e.data, { at: performance.now(), outputMs: (ctx.outputLatency || ctx.baseLatency || 0) * 1000 });
        node.connect(ctx.destination);
        await ctx.resume();
        subscribe();
        onChange(state());
        await done;
      } catch (e) {
        console.error("Ton:", e);
        wanted = false;
      }
      release = null;
      subscribe();
      if (ctx) ctx.close();
      ctx = node = null;
      if (decoder && decoder.state !== "closed") decoder.close();
      decoder = null;
      onChange(state());
    }).catch(() => { /* abgebrochen: inzwischen ausgeschaltet */ });
  }

  function toggle() {
    wanted = !wanted;
    localStorage.setItem(KEY, wanted ? "1" : "0");
    if (wanted) {
      start();
    } else {
      if (waiting) waiting.abort();
      waiting = null;
      if (release) release();
    }
    onChange(state());
  }

  // Erste Nutzeraktion: gemerkten Zustand herstellen.
  const first = () => {
    window.removeEventListener("pointerdown", first, true);
    window.removeEventListener("keydown", first, true);
    start();
  };
  window.addEventListener("pointerdown", first, true);
  window.addEventListener("keydown", first, true);

  return {
    toggle,
    state,
    stats,
    onOpen: () => { if (active()) subscribe(); }, // nach jeder neuen Verbindung
    onPacket(buf) {
      if (!active() || !node) return;
      if (!decoder) makeDecoder();
      const ts = Number(new DataView(buf).getBigUint64(2));
      times.push(ts);
      decoder.decode(new EncodedAudioChunk({ type: "key", timestamp: ts, data: new Uint8Array(buf, HEADER) }));
    },
  };
}
