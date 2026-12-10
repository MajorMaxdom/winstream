// Zwischenablage (nur Text) zwischen Browser und Windows, siehe docs/protokoll.md.
//
// Windows -> Browser: Der Server meldet jede Änderung. Nur das Fenster mit Fokus schreibt sie in die lokale
// Zwischenablage. Firefox erlaubt das nur kurz nach einer Nutzeraktion, sonst wird es bei der nächsten nachgeholt.
// Browser -> Windows: beim Einfügen (Strg+V). Gesendet wird nur, was lokal neu kopiert wurde. Sonst würde reiner
// Text die Windows-Zwischenablage überschreiben (Formatierungen, Bilder, Dateien).

const MAX_TEXT = 1000000; // wie clipboard.MaxText im Server
const norm = (s) => s.replace(/\r\n/g, "\n");

export function setupClipboard({ send }) {
  let local = null; // Inhalt der lokalen Zwischenablage, soweit bekannt
  let remote = null; // letzter Text in Windows, "" = kein Text
  let pending = null; // wartet auf eine Nutzeraktion

  // Alle winstream-Fenster dieses Browsers teilen sich eine lokale Zwischenablage.
  const others = "BroadcastChannel" in window ? new BroadcastChannel("winstream-clipboard") : null;
  if (others) others.onmessage = (e) => { local = e.data; };
  function setLocal(text) {
    local = text;
    if (others) others.postMessage(text);
  }

  async function writeLocal(text) {
    try {
      await navigator.clipboard.writeText(text);
      if (pending === text) pending = null;
      setLocal(text);
    } catch {
      if (document.hasFocus() && remote === text) pending = text;
    }
  }
  const retry = () => { if (pending !== null) writeLocal(pending); };
  window.addEventListener("keydown", retry);
  window.addEventListener("mouseup", retry);
  // Nach einem Fensterwechsel kann lokal etwas Neueres kopiert sein: nicht mehr überschreiben.
  window.addEventListener("blur", () => { pending = null; });

  // Chrome mit erteilter Erlaubnis: beim Zurückkehren gleich abgleichen, dann klappt auch Rechtsklick > Einfügen.
  window.addEventListener("focus", async () => {
    try {
      const p = await navigator.permissions.query({ name: "clipboard-read" });
      if (p.state === "granted") toServer(await navigator.clipboard.readText());
    } catch { /* Firefox kennt die Erlaubnis nicht */ }
  });

  // Lokalen Text nach Windows geben, falls er neu ist.
  function toServer(raw) {
    const text = norm(raw || "");
    if (!text || text.length > MAX_TEXT || text === local) return;
    setLocal(text);
    pending = null;
    if (text === remote) return;
    remote = text;
    send({ type: "clip", text });
  }

  return {
    toServer,
    // Button: funktioniert auch ohne Strg+V. Der Browser fragt dabei eventuell nach.
    async pull() {
      toServer(await navigator.clipboard.readText());
    },
    onServer(m) {
      remote = m.text;
      pending = null;
      if (m.text && !m.own && document.hasFocus()) writeLocal(m.text);
    },
  };
}
