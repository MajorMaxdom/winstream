// Input: mouse, wheel, keyboard and pointer lock -> JSON messages to the server (docs/protocol.md).

const MAX_BUFFERED = 256 * 1024; // drop mouse movements when the socket is backed up

export function setupInput({ canvas, fullSize, kbd, send: sendNow, buffered, isLive, onPaste, touchMode = () => "direct" }) {
  // When pasting, the local text has to reach the server before Ctrl+V. Until the browser delivers it with the paste
  // event, all input (also releasing Ctrl) waits in this queue.
  // Browsers deliver large images late. If no event arrives at all, the next paste only waits briefly.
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

  // Position in the picture (0..1), taking object-fit: contain into account.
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

  // Picture pixels per CSS pixel: captured movement should feel like the normal mouse.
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

  // Safari on iOS also sends mouse events after every touch, even when pointerdown was prevented: Windows would get
  // each tap twice. Preventing the touch events stops most of them, and the mouse handlers ignore what comes right
  // after a touch.
  let lastTouch = -Infinity;
  const fromTouch = () => performance.now() - lastTouch < 1000;
  const touched = (e) => { if (e.pointerType === "touch") lastTouch = performance.now(); };
  for (const t of ["pointerdown", "pointermove", "pointerup"]) canvas.addEventListener(t, touched, true);
  for (const t of ["touchstart", "touchmove", "touchend"]) {
    canvas.addEventListener(t, (e) => { lastTouch = performance.now(); if (e.cancelable) e.preventDefault(); }, { passive: false });
  }

  window.addEventListener("mousemove", (e) => {
    if (!ok() || buffered() > MAX_BUFFERED || fromTouch()) return;
    if (!locked && !buttonsDown && e.target !== canvas) return;
    sendMove(e);
  });

  canvas.addEventListener("mousedown", (e) => {
    if (!ok() || fromTouch()) return;
    e.preventDefault();
    canvas.focus();
    sendMove(e);
    buttonsDown |= 1 << e.button;
    send({ type: "mbtn", b: e.button, down: true });
  });

  window.addEventListener("mouseup", (e) => {
    if (e.button === 3 || e.button === 4) e.preventDefault(); // prevent the browser's back/forward
    if (!(buttonsDown & (1 << e.button))) return;
    buttonsDown &= ~(1 << e.button);
    send({ type: "mbtn", b: e.button, down: false });
  });

  canvas.addEventListener("contextmenu", (e) => e.preventDefault());

  canvas.addEventListener("wheel", (e) => {
    if (!ok()) return;
    e.preventDefault();
    // In units of WHEEL_DELTA (120 = one notch). Chrome/Edge: 100 px per notch, Firefox: 3 lines.
    const f = e.deltaMode === 1 ? 40 : e.deltaMode === 2 ? 360 : 1.2;
    send({ type: "wheel", dx: e.deltaX * f, dy: -e.deltaY * f });
  }, { passive: false });

  // Keyboard: physical key position (code); the server applies the layout.
  // Mac: Cmd acts as Ctrl (Cmd+C copies in Windows). While Cmd is held, macOS does not report the release of other
  // keys. Such keys are therefore released at once.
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

  const PANELS = "#manage, #settings, .menu";
  // A key that is still held down would be released there without Windows noticing.
  window.addEventListener("focusin", (e) => { if (e.target.closest && e.target.closest(PANELS)) reset(); });

  function onKey(e, down) {
    if (e.target.closest && e.target.closest(PANELS)) return; // they have their own buttons and fields
    if (!ok() || e.isComposing || !e.code || e.code === "Unidentified") return;
    if (down && !e.repeat && isPaste(e)) holdForPaste(); // without preventDefault, otherwise there is no paste event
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
      return; // a real keyup that may follow is superfluous then
    }
    send({ type: "key", code, down });
  }
  window.addEventListener("keydown", (e) => onKey(e, true));
  window.addEventListener("keyup", (e) => onKey(e, false));

  window.addEventListener("paste", async (e) => {
    if (!ok()) return;
    e.preventDefault();
    const viaKey = performance.now() - lastPasteKey < 2000; // a late event belongs to Ctrl+V too
    pasteWait = PASTE_WAIT;
    const d = e.clipboardData;
    const all = d ? [...d.files] : [];
    // A copied image (not a copied file icon) is called image.png in all browsers.
    const isBitmap = all.length === 1 && all[0].type.startsWith("image/") && /^image\.\w+$/.test(all[0].name);
    const upload = onPaste({
      text: d ? d.getData("text/plain") : "",
      image: isBitmap ? all[0] : null,
      files: isBitmap ? [] : all,
    });
    if (viaKey) {
      // Images and files have to arrive in Windows first. Large files do not block the input: then this Ctrl+V is
      // left out, and a message tells as soon as they are ready.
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
    // Pasting from the browser menu or the phone keyboard: trigger Ctrl+V ourselves.
    for (const down of [true, false]) {
      for (const code of down ? ["ControlLeft", "KeyV"] : ["KeyV", "ControlLeft"]) send({ type: "key", code, down });
    }
  });

  // Nothing may get stuck when the window loses the focus.
  function reset() {
    buttonsDown = 0;
    cmdDown = false;
    send({ type: "reset" });
  }
  window.addEventListener("blur", reset);
  document.addEventListener("visibilitychange", () => { if (document.hidden) reset(); });

  // ---- Touch ----
  // Tap = click, long press = right click, drag = drag with the button pressed,
  // two fingers = scroll (the content follows the fingers). A double tap close to the last tap uses the same
  // position, otherwise Windows does not recognize the double click because fingers are imprecise.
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
    if (e.pointerType !== "touch" || !ok() || trackpad()) return;
    e.preventDefault(); // no additional mouse events from the browser
    try { canvas.setPointerCapture(e.pointerId); } catch { /* pointer already gone */ }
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
      gesture.last = centroid(); // one finger stays: keep scrolling when the second one comes back
      return;
    }
    if (touches.size === 0) endGesture();
  }
  canvas.addEventListener("pointerup", touchEnd);
  canvas.addEventListener("pointercancel", touchEnd);

  // ---- Touch as a trackpad ----
  // One finger moves the pointer like on a laptop, nothing is pressed. Tap = click where the pointer is,
  // two-finger tap or long press = right click, two fingers = scroll, tap and touch again and move = drag with the
  // button pressed, double tap = double click. A tap waits a moment before it clicks: if the finger comes back it
  // becomes a drag, and Windows sees no stray click before it (click + drag on a title bar is a double click there).
  const TAP_WAIT = 250, TWO_TAP_MS = 300;
  const trackpad = () => touchMode() === "trackpad";
  const fingers = new Map(); // pointerId -> {x, y}
  let tp = null; // {mode: "pending"|"move"|"drag"|"scroll"|"done", again, sx, sy, lx, ly, lt, t0, timer, start, last, two}
  let tapHeld = false, tapTimer = 0; // a tap whose click is still held back

  function click(b) {
    send({ type: "mbtn", b, down: true });
    send({ type: "mbtn", b, down: false });
  }
  function fingerCenter() {
    let x = 0, y = 0;
    for (const f of fingers.values()) { x += f.x; y += f.y; }
    return { x: x / fingers.size, y: y / fingers.size };
  }
  function endTrackpad() {
    if (tp) {
      clearTimeout(tp.timer);
      if (tp.mode === "drag") send({ type: "mbtn", b: 0, down: false });
    }
    tp = null;
  }
  // Movement 1:1 with the picture, faster swipes go further, slow ones are finer.
  function pointerBy(e) {
    const now = performance.now();
    const dx = e.clientX - tp.lx, dy = e.clientY - tp.ly, dt = Math.max(1, now - tp.lt);
    tp.lx = e.clientX; tp.ly = e.clientY; tp.lt = now;
    if (buffered() > MAX_BUFFERED) return;
    const gain = videoScale() * Math.min(2.5, Math.max(0.6, 0.5 + Math.hypot(dx, dy) / dt));
    send({ type: "mrel", dx: dx * gain, dy: dy * gain });
  }

  canvas.addEventListener("pointerdown", (e) => {
    if (e.pointerType !== "touch" || !ok() || !trackpad()) return;
    e.preventDefault();
    try { canvas.setPointerCapture(e.pointerId); } catch { /* pointer already gone */ }
    fingers.set(e.pointerId, { x: e.clientX, y: e.clientY });
    const now = performance.now();
    if (fingers.size === 1) {
      const again = tapHeld;
      if (again) { clearTimeout(tapTimer); tapHeld = false; }
      tp = { mode: "pending", again, sx: e.clientX, sy: e.clientY, lx: e.clientX, ly: e.clientY, lt: now, t0: now };
      if (!again) tp.timer = setTimeout(() => {
        if (!tp || tp.mode !== "pending") return;
        click(2);
        tp.mode = "done";
        if (navigator.vibrate) navigator.vibrate(15);
      }, LONG_PRESS);
    } else if (fingers.size === 2) {
      const wasScroll = tp && tp.mode === "scroll";
      if (tp && tp.again && tp.mode === "pending") click(0); // the held tap was a click after all
      endTrackpad();
      const c = fingerCenter();
      tp = { mode: "scroll", start: c, last: c, two: !wasScroll, t0: now };
    }
  }, { passive: false });

  canvas.addEventListener("pointermove", (e) => {
    if (e.pointerType !== "touch" || !fingers.has(e.pointerId)) return;
    fingers.set(e.pointerId, { x: e.clientX, y: e.clientY });
    if (!tp || !ok()) return;
    if (tp.mode === "pending" && Math.hypot(e.clientX - tp.sx, e.clientY - tp.sy) > MOVE_TOL) {
      clearTimeout(tp.timer);
      tp.mode = tp.again ? "drag" : "move";
      if (tp.again) send({ type: "mbtn", b: 0, down: true });
    }
    if ((tp.mode === "move" || tp.mode === "drag") && fingers.size === 1) {
      pointerBy(e);
    } else if (tp.mode === "scroll" && fingers.size >= 2) {
      const c = fingerCenter();
      if (tp.two) {
        if (Math.hypot(c.x - tp.start.x, c.y - tp.start.y) <= MOVE_TOL) return; // maybe still a two-finger tap
        tp.two = false;
      }
      send({ type: "wheel", dx: -(c.x - tp.last.x) * TOUCH_WHEEL, dy: (c.y - tp.last.y) * TOUCH_WHEEL });
      tp.last = c;
    }
  });

  function trackpadEnd(e) {
    if (e.pointerType !== "touch" || !fingers.delete(e.pointerId)) return;
    const now = performance.now();
    if (tp && tp.mode === "pending" && e.type === "pointerup") {
      clearTimeout(tp.timer);
      if (tp.again) { // second tap: double click
        click(0);
        click(0);
      } else {
        tapHeld = true;
        tapTimer = setTimeout(() => { tapHeld = false; click(0); }, TAP_WAIT);
      }
      tp.mode = "done";
    }
    if (tp && tp.mode === "scroll") {
      if (fingers.size > 0) { tp.last = fingerCenter(); return; }
      if (tp.two && e.type === "pointerup" && now - tp.t0 < TWO_TAP_MS) click(2);
    }
    if (fingers.size === 0) endTrackpad();
  }
  canvas.addEventListener("pointerup", trackpadEnd);
  canvas.addEventListener("pointercancel", trackpadEnd);

  // ---- On-screen keyboard (phones) ----
  // An invisible text field calls up the keyboard. Phone keyboards deliver no key codes, so the text goes to the
  // server as Unicode. A placeholder character in the field makes Backspace trigger an event even when the field
  // is "empty".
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

  // Pointer lock: relative movement, for example for 3D applications. Esc ends it.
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
      // Without unadjustedMovement: the mouse speed of the local system applies, as usual.
      const p = canvas.requestPointerLock();
      if (p && p.catch) p.catch(() => {});
    },
    // Presses the keys together, for combinations the local computer keeps to itself.
    sendKeys(...codes) {
      reset(); // a key that is still held down would change the combination
      for (const code of codes) send({ type: "key", code, down: true });
      for (const code of codes.reverse()) send({ type: "key", code, down: false });
    },
    toggleKeyboard() {
      if (kbdOpen) kbd.blur();
      else kbd.focus();
    },
    keyboardOpen: () => kbdOpen,
    reset,
  };
}
