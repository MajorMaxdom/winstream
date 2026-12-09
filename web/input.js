// Eingabe: Maus, Mausrad, Tastatur und Pointer Lock -> JSON-Nachrichten an den Server (docs/protokoll.md).

const MAX_BUFFERED = 256 * 1024; // Mausbewegungen verwerfen, wenn der Socket sich staut

export function setupInput({ canvas, send, buffered, isLive }) {
  let buttonsDown = 0;
  let locked = false;

  const ok = () => isLive();

  // Position im Bild (0..1) unter Berücksichtigung von object-fit: contain.
  function normPos(e) {
    const r = canvas.getBoundingClientRect();
    const vw = canvas.width, vh = canvas.height;
    if (!vw || !vh) return null;
    const scale = Math.min(r.width / vw, r.height / vh);
    const dw = vw * scale, dh = vh * scale;
    const ox = r.left + (r.width - dw) / 2, oy = r.top + (r.height - dh) / 2;
    return { x: (e.clientX - ox) / dw, y: (e.clientY - oy) / dh };
  }

  function overImage(p) {
    return p && p.x >= 0 && p.x <= 1 && p.y >= 0 && p.y <= 1;
  }

  // Bildpixel pro CSS-Pixel: Gefangene Bewegung soll sich wie die normale Maus anfühlen.
  function videoScale() {
    const r = canvas.getBoundingClientRect();
    if (!canvas.width || !r.width) return 1;
    return 1 / Math.min(r.width / canvas.width, r.height / canvas.height);
  }

  function sendMove(e) {
    if (locked) {
      if (e.movementX || e.movementY) {
        const s = videoScale();
        send({ type: "mrel", dx: e.movementX * s, dy: e.movementY * s });
      }
      return;
    }
    const p = normPos(e);
    if (overImage(p) || buttonsDown) send({ type: "mabs", x: p.x, y: p.y });
  }

  window.addEventListener("mousemove", (e) => {
    if (!ok() || buffered() > MAX_BUFFERED) return;
    if (!locked && !buttonsDown && e.target !== canvas) return;
    sendMove(e);
  });

  canvas.addEventListener("mousedown", (e) => {
    if (!ok()) return;
    e.preventDefault();
    canvas.focus();
    sendMove(e);
    buttonsDown |= 1 << e.button;
    send({ type: "mbtn", b: e.button, down: true });
  });

  window.addEventListener("mouseup", (e) => {
    if (e.button === 3 || e.button === 4) e.preventDefault(); // Browser-Zurück/Vor verhindern
    if (!(buttonsDown & (1 << e.button))) return;
    buttonsDown &= ~(1 << e.button);
    send({ type: "mbtn", b: e.button, down: false });
  });

  canvas.addEventListener("contextmenu", (e) => e.preventDefault());

  canvas.addEventListener("wheel", (e) => {
    if (!ok()) return;
    e.preventDefault();
    // In WHEEL_DELTA-Einheiten (120 = eine Raste). Chrome/Edge: 100 px pro Raste, Firefox: 3 Zeilen.
    const f = e.deltaMode === 1 ? 40 : e.deltaMode === 2 ? 360 : 1.2;
    send({ type: "wheel", dx: e.deltaX * f, dy: -e.deltaY * f });
  }, { passive: false });

  // Tastatur: physische Tastenposition (code); das Layout wendet der Server an.
  // Mac: Cmd wirkt als Strg (Cmd+C kopiert in Windows). Solange Cmd gedrückt ist, meldet macOS das
  // Loslassen anderer Tasten nicht. Solche Tasten werden deshalb sofort wieder losgelassen.
  const isMac = /Mac/.test(navigator.platform || navigator.userAgent);
  const MAC_CMD = { MetaLeft: "ControlLeft", MetaRight: "ControlRight", OSLeft: "ControlLeft", OSRight: "ControlRight" };
  const MODIFIERS = new Set(["ShiftLeft", "ShiftRight", "ControlLeft", "ControlRight", "AltLeft", "AltRight",
    "MetaLeft", "MetaRight", "OSLeft", "OSRight", "CapsLock"]);
  let cmdDown = false;

  function onKey(e, down) {
    if (!ok() || e.isComposing || !e.code || e.code === "Unidentified") return;
    e.preventDefault();
    let code = e.code;
    if (isMac && MAC_CMD[code]) {
      cmdDown = down;
      code = MAC_CMD[code];
    }
    if (isMac && cmdDown && !MODIFIERS.has(code)) {
      if (down) {
        send({ type: "key", code, down: true });
        send({ type: "key", code, down: false });
      }
      return; // ein eventuelles echtes keyup ist dann überflüssig
    }
    send({ type: "key", code, down });
  }
  window.addEventListener("keydown", (e) => onKey(e, true));
  window.addEventListener("keyup", (e) => onKey(e, false));

  // Nichts darf hängen bleiben, wenn das Fenster den Fokus verliert.
  function reset() {
    buttonsDown = 0;
    cmdDown = false;
    send({ type: "reset" });
  }
  window.addEventListener("blur", reset);
  document.addEventListener("visibilitychange", () => { if (document.hidden) reset(); });

  // Pointer Lock: relative Bewegung, z. B. für 3D-Anwendungen. Esc beendet ihn.
  document.addEventListener("pointerlockchange", () => {
    locked = document.pointerLockElement === canvas;
    document.body.classList.toggle("locked", locked);
  });

  return {
    togglePointerLock() {
      if (locked) {
        document.exitPointerLock();
        return;
      }
      // Ohne unadjustedMovement: Die Mausgeschwindigkeit des lokalen Systems gilt, wie gewohnt.
      const p = canvas.requestPointerLock();
      if (p && p.catch) p.catch(() => {});
    },
    // Strg+Alt+Entf kann der Browser nicht senden und SendInput nicht auslösen: Task-Manager stattdessen.
    sendTaskManager() {
      const keys = ["ControlLeft", "ShiftLeft", "Escape"];
      for (const code of keys) send({ type: "key", code, down: true });
      for (const code of keys.reverse()) send({ type: "key", code, down: false });
    },
    // Windows-Taste (auf dem Mac ist Cmd = Strg)
    sendWinKey() {
      send({ type: "key", code: "MetaLeft", down: true });
      send({ type: "key", code: "MetaLeft", down: false });
    },
    reset,
  };
}
