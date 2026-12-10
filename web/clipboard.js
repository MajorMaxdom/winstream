// Zwischenablage (Text, Bilder, Dateien) zwischen Browser und Windows, siehe docs/protokoll.md.
//
// Windows -> Browser: Der Server meldet jede Änderung. Nur das Fenster mit Fokus schreibt sie in die lokale
// Zwischenablage. Firefox erlaubt das nur kurz nach einer Nutzeraktion, sonst wird es bei der nächsten nachgeholt.
// Browser -> Windows: beim Einfügen (Strg+V). Gesendet wird nur, was lokal neu kopiert wurde. Sonst würde die
// Windows-Zwischenablage ohne Not überschrieben (Formatierungen, Dateien).
// Bilder laufen als PNG per HTTP (/clip), damit sie den Videostrom im WebSocket nicht aufhalten.
// Dateien ebenso (/files). In die lokale Zwischenablage darf ein Browser keine Dateien legen: Dafür gibt es den
// Download-Button.

const MAX_TEXT = 1000000; // wie clipboard.MaxText im Server
const MAX_PNG = 32 * 1024 * 1024; // wie clipboard.MaxPNG
const norm = (s) => s.replace(/\r\n/g, "\n");
const PATHS = /^(?:(?:file:\/\/)?\/[^\n]*(?:\r?\n|$))+$/;

// Liefert das Bild als PNG und einen Schlüssel über die Pixel. Die Datei selbst taugt nicht zum Vergleichen:
// Browser kodieren Bilder beim Kopieren neu.
async function readImage(blob) {
  const bmp = await createImageBitmap(blob);
  const c = new OffscreenCanvas(bmp.width, bmp.height);
  const ctx = c.getContext("2d", { willReadFrequently: true });
  ctx.drawImage(bmp, 0, 0);
  bmp.close();
  const px = ctx.getImageData(0, 0, c.width, c.height).data;
  const sum = new Uint8Array(await crypto.subtle.digest("SHA-256", px));
  const png = blob.type === "image/png" ? blob : await c.convertToBlob({ type: "image/png" });
  return { png, key: `\u0000img:${c.width}x${c.height}:${sum.join(",")}` };
}

export function setupClipboard({ send, toast, onFiles }) {
  let local = null; // Inhalt der lokalen Zwischenablage, soweit bekannt: Text oder Schlüssel eines Bildes
  let remote = null; // ebenso für Windows
  let pending = null; // Funktion, die das Schreiben bei der nächsten Nutzeraktion nachholt
  let gen = 0; // zählt die Meldungen des Servers: Überholte Bilder werden verworfen
  let upload = null; // laufende Übertragung eines Bildes nach Windows
  let filesText = null; // Text, den Dateimanager zu kopierten Dateien mitliefern (die Pfade)
  // Gezogene Dateien liegen nur in Windows, lokal bleibt der alte Inhalt. Das nächste Strg+V soll sie einfügen und
  // den alten Inhalt nicht nach Windows schicken, sondern sich nur merken.
  let dropped = false;

  // Alle winstream-Fenster dieses Browsers teilen sich eine lokale Zwischenablage.
  const others = "BroadcastChannel" in window ? new BroadcastChannel("winstream-clipboard") : null;
  if (others) others.onmessage = (e) => { local = e.data; };
  function setLocal(key) {
    local = key;
    if (others) others.postMessage(key);
  }

  async function writeLocal(key, write) {
    const mine = gen;
    const attempt = async () => {
      try {
        await write();
        if (pending === attempt) pending = null;
        setLocal(key);
      } catch {
        if (document.hasFocus() && gen === mine) pending = attempt;
      }
    };
    await attempt();
  }
  const retry = () => { if (pending) pending(); };
  window.addEventListener("keydown", retry);
  window.addEventListener("mouseup", retry);
  // Nach einem Fensterwechsel kann lokal etwas Neueres kopiert sein: nicht mehr überschreiben.
  window.addEventListener("blur", () => { pending = null; dropped = false; });

  function textToServer(raw, adopt) {
    const text = norm(raw);
    if (text.length > MAX_TEXT || text === local) return;
    setLocal(text);
    pending = null;
    if (adopt || text === remote) return;
    remote = text;
    send({ type: "clip", text });
  }

  async function imageToServer(blob, adopt) {
    if (blob.size > MAX_PNG) return;
    const { png, key } = await readImage(blob);
    if (key === local || png.size > MAX_PNG) return;
    pending = null;
    if (!adopt && key !== remote) {
      const r = await fetch("clip", { method: "POST", headers: { "Content-Type": "image/png" }, body: png });
      if (!r.ok) throw new Error(`Bild nicht übernommen (${r.status})`);
      remote = key;
    }
    setLocal(key);
  }

  // Ergebnis: true, wenn die Dateien in der Windows-Zwischenablage liegen.
  function filesToServer(files, { drop = false, adopt = false }) {
    const key = `\u0000files:${files.map((f) => `${f.name}|${f.size}|${f.lastModified}`).join("/")}`;
    if (!drop && (adopt || key === local || key === remote)) { // nichts zu übertragen
      setLocal(key);
      return null;
    }
    const what = files.length === 1 ? files[0].name : `${files.length} Dateien`;
    const form = new FormData();
    for (const f of files) form.append("f", f, f.name);
    return new Promise((resolve) => {
      const x = new XMLHttpRequest(); // fetch meldet keinen Fortschritt
      const show = (p) => toast(`Übertrage ${what} … ${p} %`, 0);
      x.upload.onprogress = (e) => { if (e.lengthComputable) show(Math.floor((e.loaded / e.total) * 100)); };
      x.onload = () => {
        const ok = x.status === 204;
        if (ok) {
          if (drop) dropped = true;
          else setLocal(key);
          remote = key;
          pending = null;
        }
        toast(ok ? `${what}: bereit, in Windows mit Strg+V einfügen` : `${what}: Übertragung abgelehnt (${x.status})`, ok ? 4000 : 8000);
        resolve(ok);
      };
      // Auch Ordner landen hier: Browser können sie so nicht lesen.
      x.onerror = () => {
        toast(`${what}: Übertragung fehlgeschlagen. Ordner bitte vorher als ZIP packen.`, 8000);
        resolve(false);
      };
      x.open("POST", "files");
      x.send(form);
      show(0);
    });
  }

  // Lokalen Inhalt nach Windows geben, falls er neu ist. Text hat Vorrang (z. B. Zellen aus Tabellen).
  // Bei Bildern kommt ein Promise zurück, das nach der Übertragung endet.
  function toServer({ text, image, files }) {
    if (text && !(files && files.length) && norm(text) === filesText) return null; // nur die Pfade schon bekannter Dateien
    const adopt = dropped;
    if (text || image || (files && files.length)) dropped = false;
    if (files && files.length) {
      filesText = text ? norm(text) : null;
      const p = filesToServer(files, { adopt });
      return p ? { files: true, done: p } : null;
    }
    filesText = null;
    if (text) {
      textToServer(text, adopt);
      return upload && { done: upload };
    }
    if (image) {
      const p = (upload || Promise.resolve()).then(() => imageToServer(image, adopt))
        .catch((e) => console.warn("Zwischenablage:", e))
        .finally(() => { if (upload === p) upload = null; });
      upload = p;
    }
    return upload && { done: upload };
  }

  async function pull(auto) {
    if (!navigator.clipboard.read) return toServer({ text: await navigator.clipboard.readText() });
    for (const item of await navigator.clipboard.read()) {
      if (item.types.includes("text/plain")) {
        const text = await (await item.getType("text/plain")).text();
        // Kopierte Dateien sind hier nur als Pfade sichtbar. Die eigentlichen Dateien liefert erst Strg+V.
        if (auto && PATHS.test(text.trim())) return null;
        if (text) return toServer({ text });
      }
      const type = item.types.find((t) => t.startsWith("image/"));
      if (type) return toServer({ image: await item.getType(type) });
    }
  }

  // Chrome mit erteilter Erlaubnis: beim Zurückkehren gleich abgleichen, dann klappt auch Rechtsklick > Einfügen.
  window.addEventListener("focus", async () => {
    try {
      const p = await navigator.permissions.query({ name: "clipboard-read" });
      if (p.state === "granted") await pull(true);
    } catch { /* Firefox kennt die Erlaubnis nicht */ }
  });

  async function imageFromServer(seq) {
    const mine = gen;
    const r = await fetch(`clip?seq=${seq}`, { cache: "no-store" });
    if (!r.ok) return; // inzwischen wurde etwas anderes kopiert
    const { png, key } = await readImage(await r.blob());
    if (gen !== mine || !document.hasFocus()) return;
    remote = key;
    await writeLocal(key, () => navigator.clipboard.write([new ClipboardItem({ "image/png": png })]));
  }

  return {
    toServer,
    dropFiles: (files) => filesToServer(files, { drop: true }),
    pull, // Button: funktioniert auch ohne Strg+V. Der Browser fragt dabei eventuell nach.
    onServer(m) {
      gen++;
      pending = null;
      if (!m.own) dropped = false;
      onFiles(m.files && !m.own ? { count: m.files, name: m.name, seq: m.seq } : null);
      if (m.files) {
        if (!m.own) remote = null;
        return;
      }
      remote = m.image ? null : m.text; // den Schlüssel eines Bildes kennt erst, wer es geladen hat
      if (m.own || !document.hasFocus()) return;
      if (m.text) writeLocal(m.text, () => navigator.clipboard.writeText(m.text));
      else if (m.image) imageFromServer(m.image).catch((e) => console.warn("Zwischenablage:", e));
    },
  };
}
