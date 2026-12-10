// Eingabe: Maus, Mausrad, Tastatur und Pointer Lock -> JSON-Nachrichten an den Server (docs/protokoll.md).

const MAX_BUFFERED = 256 * 1024; // Mausbewegungen verwerfen, wenn der Socket sich staut

export function setupInput({ canvas, fullSize, kbd, send: sendNow, buffered, isLive, onPaste }) {
  // Beim Einfügen muss der lokale Text vor Strg+V beim Server sein. Bis der Browser ihn per paste-Event liefert,
  // warten alle Eingaben (auch das Loslassen von Strg) in dieser Schlange.
  // Große Bilder liefert der Browser erst spät. Kommt gar kein Event, wartet das nächste Einfügen nur noch kurz.
  const PASTE_WAIT = 1500, PASTE_WAIT_SHORT = 300, UPLOAD_WAIT = 15000, FILES_WAIT = 2000; // ms
  let pasteWait = PASTE_WAIT;
  let held = null;
  let pasteTimer = 0;
  let lastPasteKey = -Infinity;
  const send = (m) => { if (held) held.push(m); else sendNow(m); };
  function holdForPaste() {
    if (held) return;
    held = [];
    lastPasteKey = performance.now();
    pasteTimer = setTimeout(() => {
      pasteWait = PASTE_WAIT_SHORT;
      releaseHeld();
    }, pasteWait);
  }
  function releaseHeld() {
    clearTimeout(pasteTimer);
    const q = held || [];
    held = null;
    for (const m of q) sendNow(m);
  }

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
    const s = fullSize();
    return 1 / Math.min(r.width / s.w, r.height / s.h);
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

  function isPaste(e) {
    if (e.altKey) return false; // AltGr
    if (e.code === "KeyV") return isMac ? e.metaKey : e.ctrlKey && !e.metaKey;
    return e.code === "Insert" && e.shiftKey && !e.ctrlKey;
  }

  function onKey(e, down) {
    if (e.target.closest && e.target.closest("#manage")) return; // the panel has its own buttons and fields
    if (!ok() || e.isComposing || !e.code || e.code === "Unidentified") return;
    if (down && !e.repeat && isPaste(e)) holdForPaste(); // ohne preventDefault, sonst kommt kein paste-Event
    else e.preventDefault();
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

  window.addEventListener("paste", async (e) => {
    if (!ok()) return;
    e.preventDefault();
    const viaKey = performance.now() - lastPasteKey < 2000; // auch ein verspätetes Event gehört zu Strg+V
    pasteWait = PASTE_WAIT;
    const d = e.clipboardData;
    const all = d ? [...d.files] : [];
    // Ein kopiertes Bild (kein kopiertes Dateisymbol) heißt in allen Browsern image.png.
    const isBitmap = all.length === 1 && all[0].type.startsWith("image/") && /^image\.\w+$/.test(all[0].name);
    const upload = onPaste({
      text: d ? d.getData("text/plain") : "",
      image: isBitmap ? all[0] : null,
      files: isBitmap ? [] : all,
    });
    if (viaKey) {
      // Bilder und Dateien müssen erst in Windows angekommen sein. Große Dateien blockieren die Eingabe nicht: Dann
      // entfällt dieses Strg+V, und ein Hinweis meldet, sobald sie bereit sind.
      clearTimeout(pasteTimer);
      if (held && upload) {
        const mine = held;
        const done = (ok) => {
          if (held !== mine) return;
          if (upload.files && !ok) held = held.filter((m) => m.type !== "key" || (m.code !== "KeyV" && m.code !== "Insert"));
          releaseHeld();
        };
        pasteTimer = setTimeout(() => done(false), upload.files ? FILES_WAIT : UPLOAD_WAIT);
        upload.done.then(done);
      } else {
        releaseHeld();
      }
      return;
    }
    if (upload && (await upload.done) === false) return;
    // Einfügen über das Browsermenü oder die Handytastatur: Strg+V selbst auslösen.
    for (const down of [true, false]) {
      for (const code of down ? ["ControlLeft", "KeyV"] : ["KeyV", "ControlLeft"]) send({ type: "key", code, down });
    }
  });

  // Nichts darf hängen bleiben, wenn das Fenster den Fokus verliert.
  function reset() {
    buttonsDown = 0;
    cmdDown = false;
    send({ type: "reset" });
  }
  window.addEventListener("blur", reset);
  document.addEventListener("visibilitychange", () => { if (document.hidden) reset(); });

  // ---- Touch ----
  // Tippen = Klick, langes Drücken = Rechtsklick, Ziehen = Maus mit gedrückter Taste ziehen,
  // zwei Finger = Scrollen (der Inhalt folgt den Fingern). Ein Doppeltipp nahe am letzten Tipp nutzt
  // dieselbe Position, sonst erkennt Windows den Doppelklick wegen der Fingerungenauigkeit nicht.
  const LONG_PRESS = 500, MOVE_TOL = 10, DOUBLE_TAP_MS = 400, DOUBLE_TAP_PX = 24, TOUCH_WHEEL = 3;
  const touches = new Map(); // pointerId -> {x, y}
  let gesture = null; // {mode: "pending"|"drag"|"scroll"|"done", sx, sy, p, timer, last}
  let lastTap = null; // {t, x, y, p}

  function centroid() {
    let x = 0, y = 0;
    for (const t of touches.values()) { x += t.x; y += t.y; }
    return { x: x / touches.size, y: y / touches.size };
  }

  function endGesture() {
    if (gesture) {
      clearTimeout(gesture.timer);
      if (gesture.mode === "drag") send({ type: "mbtn", b: 0, down: false });
    }
    gesture = null;
  }

  canvas.addEventListener("pointerdown", (e) => {
    if (e.pointerType !== "touch" || !ok()) return;
    e.preventDefault(); // keine zusätzlichen Maus-Events vom Browser
    canvas.setPointerCapture(e.pointerId);
    touches.set(e.pointerId, { x: e.clientX, y: e.clientY });
    if (touches.size === 1) {
      let p = normPos(e);
      if (!overImage(p)) return;
      const now = performance.now();
      if (lastTap && now - lastTap.t < DOUBLE_TAP_MS &&
          Math.hypot(e.clientX - lastTap.x, e.clientY - lastTap.y) < DOUBLE_TAP_PX) p = lastTap.p;
      send({ type: "mabs", x: p.x, y: p.y });
      gesture = { mode: "pending", sx: e.clientX, sy: e.clientY, p };
      gesture.timer = setTimeout(() => {
        if (!gesture || gesture.mode !== "pending") return;
        send({ type: "mbtn", b: 2, down: true });
        send({ type: "mbtn", b: 2, down: false });
        gesture.mode = "done";
        if (navigator.vibrate) navigator.vibrate(15);
      }, LONG_PRESS);
    } else if (touches.size === 2) {
      endGesture();
      gesture = { mode: "scroll", last: centroid() };
    }
  }, { passive: false });

  canvas.addEventListener("pointermove", (e) => {
    if (e.pointerType !== "touch" || !touches.has(e.pointerId)) return;
    touches.set(e.pointerId, { x: e.clientX, y: e.clientY });
    if (!gesture || !ok()) return;
    if (gesture.mode === "pending" && Math.hypot(e.clientX - gesture.sx, e.clientY - gesture.sy) > MOVE_TOL) {
      clearTimeout(gesture.timer);
      gesture.mode = "drag";
      send({ type: "mbtn", b: 0, down: true });
    }
    if (gesture.mode === "drag") {
      if (buffered() > MAX_BUFFERED) return;
      const p = normPos(e);
      if (p) send({ type: "mabs", x: p.x, y: p.y });
    } else if (gesture.mode === "scroll" && touches.size >= 2) {
      const c = centroid();
      send({ type: "wheel", dx: -(c.x - gesture.last.x) * TOUCH_WHEEL, dy: (c.y - gesture.last.y) * TOUCH_WHEEL });
      gesture.last = c;
    }
  });

  function touchEnd(e) {
    if (e.pointerType !== "touch" || !touches.delete(e.pointerId)) return;
    if (gesture && gesture.mode === "pending" && e.type === "pointerup") {
      clearTimeout(gesture.timer);
      send({ type: "mbtn", b: 0, down: true });
      send({ type: "mbtn", b: 0, down: false });
      lastTap = { t: performance.now(), x: gesture.sx, y: gesture.sy, p: gesture.p };
      gesture.mode = "done";
    }
    if (gesture && gesture.mode === "scroll" && touches.size === 1) {
      gesture.last = centroid(); // ein Finger bleibt: weiter scrollen, wenn der zweite zurückkommt
      return;
    }
    if (touches.size === 0) endGesture();
  }
  canvas.addEventListener("pointerup", touchEnd);
  canvas.addEventListener("pointercancel", touchEnd);

  // ---- Bildschirmtastatur (Handy) ----
  // Ein unsichtbares Textfeld holt die Tastatur. Handy-Tastaturen liefern keine Tastencodes, deshalb geht
  // der Text als Unicode an den Server. Ein Platzhalterzeichen im Feld sorgt dafür, dass Rücktaste auch bei
  // "leerem" Feld ein Ereignis auslöst.
  const SENTINEL = " ";
  let kbdOpen = false;
  function resetKbd() {
    kbd.value = SENTINEL;
    kbd.setSelectionRange(1, 1);
  }
  function tap(code) {
    send({ type: "key", code, down: true });
    send({ type: "key", code, down: false });
  }
  function flushKbd() {
    const v = kbd.value;
    if (v.length < SENTINEL.length) tap("Backspace");
    else if (v.length > SENTINEL.length) send({ type: "text", text: v.slice(SENTINEL.length) });
    resetKbd();
  }
  kbd.addEventListener("beforeinput", (e) => {
    if (!ok()) return;
    switch (e.inputType) {
      case "insertText":
        if (e.isComposing) return;
        e.preventDefault();
        if (e.data) send({ type: "text", text: e.data });
        return;
      case "insertLineBreak":
      case "insertParagraph":
        e.preventDefault();
        tap("Enter");
        return;
      case "deleteContentBackward":
        if (e.isComposing) return;
        e.preventDefault();
        tap("Backspace");
        return;
    }
  });
  kbd.addEventListener("input", (e) => { if (!e.isComposing) flushKbd(); });
  kbd.addEventListener("compositionend", () => flushKbd());
  kbd.addEventListener("focus", () => { kbdOpen = true; resetKbd(); document.body.classList.add("kbd-open"); });
  kbd.addEventListener("blur", () => { kbdOpen = false; document.body.classList.remove("kbd-open"); });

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
    toggleKeyboard() {
      if (kbdOpen) kbd.blur();
      else kbd.focus();
    },
    keyboardOpen: () => kbdOpen,
    reset,
  };
}
