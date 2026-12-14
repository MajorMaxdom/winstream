(async () => {
  const $ = (id) => document.getElementById(id);
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const log = [];
  let fail = 0;
  const now = () => { if ($("settings").hidden) $("btn-settings").click(); return $("set-now").textContent.replace("\n", " | "); };
  const until = async (name, test) => {
    for (let i = 0; i < 60; i++) {
      if (test(now())) { log.push(`ok     ${name}: ${now()}`); return; }
      await sleep(250);
    }
    fail++;
    log.push(`FAILED ${name}: ${now()}`);
  };
  const set = (id, v) => { $(id).value = v; $(id).dispatchEvent(new Event("change")); };
  if (location.search.includes("shot")) {
    // The browser takes the screenshot once the page is loaded, so an image holds that up until everything is in place.
    const hold = new Image();
    hold.hidden = true;
    hold.src = "hold";
    document.body.append(hold);
    const menu = new URLSearchParams(location.search).get("menu"); // left, right, top or bottom: the open menu there
    if (menu) localStorage.setItem("winstream.menu", JSON.stringify({ side: menu, pos: 0.3 }));
    for (let i = 0; i < 100 && !$("status").dataset.level; i++) await sleep(100);
    (location.search.includes("manage") ? $("btn-manage") : $("btn-settings")).click();
    if (menu) $("handle").click();
    await sleep(1500);
    await fetch("ready", { method: "POST" });
    return;
  }
  if (document.readyState !== "complete") await new Promise((r) => addEventListener("load", r, { once: true }));
  const finish = async () => {
    log.push(fail ? `${fail} FAILED` : "ALL OK");
    await fetch("uitest", { method: "POST", body: log.join("\n") });
  };
  const check = (name, ok, detail = "") => { if (!ok) fail++; log.push(`${ok ? "ok    " : "FAILED"} ${name} ${detail}`); };
  if (document.body.classList.contains("start")) { // start page: desktop, programs, open windows
    for (let i = 0; i < 40 && !document.querySelector("#apps a, #apps-empty:not([hidden])"); i++) await sleep(100);
    const apps = [...document.querySelectorAll("#apps a")], wins = [...document.querySelectorAll("#windows a")];
    check("desktop tile", $("tile-desktop").getAttribute("href") === "/desktop");
    check("programs listed", apps.length > 0 && apps[0].getAttribute("href") === "/?app=0", apps.map((a) => a.textContent).join(", "));
    check("open windows listed", wins.length > 0 && /^\/\?window=\d+$/.test(wins[0].getAttribute("href")), `${wins.length} windows`);
    check("no error", $("error").hidden, $("error").textContent);
    return finish();
  }
  if (new URLSearchParams(location.search).has("app")) { // the stream page of a single program
    for (let i = 0; i < 200 && $("status").dataset.state !== "live"; i++) await sleep(100);
    check("program streams", $("status").dataset.state === "live", $("status").dataset.state);
    check("title names the program", / – winstream$/.test(document.title) && !document.title.startsWith("Program"), document.title);
    const shown = (id) => getComputedStyle($(id)).display !== "none";
    check("screen buttons hidden", !shown("btn-gather") && !shown("btn-switch") && !shown("btn-monitors") && !shown("btn-screen"));
    check("start page button", shown("btn-home"));
    check("scaling can be chosen", !$("zoom").disabled);
    const c = $("screen"), st = $("stage");
    const ratio = (c.width / c.height) / (st.clientWidth / st.clientHeight);
    check("picture has the shape of the window", c.width > 0 && Math.abs(ratio - 1) < 0.03, `${c.width}x${c.height} for ${st.clientWidth}x${st.clientHeight}`);
    return finish();
  }
  const detach = location.search.includes("detach");
  if (detach || location.search.includes("freeze")) {
    const state = async (want) => {
      const t = performance.now();
      while ($("status").dataset.state !== want && performance.now() - t < 25000) await sleep(50);
      const ok = $("status").dataset.state === want;
      if (!ok) fail++;
      log.push(`${ok ? "ok    " : "FAILED"} ${want} after ${((performance.now() - t) / 1000).toFixed(1)} s`);
    };
    await state("live");
    await sleep(2000);
    await fetch(detach ? "detach" : "freeze", { method: "POST" });
    await state("error");
    await state("live");
    log.push(fail ? `${fail} FAILED` : "ALL OK");
    await fetch("uitest", { method: "POST", body: log.join("\n") });
    return;
  }
  if (location.search.includes("guest")) {
    const fps = () => { if ($("stats").hidden) $("btn-stats").click(); return +($("stats").textContent.match(/^fps +(\d+)/m) || [0, 0])[1]; };
    for (let i = 0; i < 60 && fps() < 10; i++) await sleep(250);
    await sleep(500);
    const hidden = ["btn-manage", "btn-settings", "btn-files", "btn-clip", "btn-win", "btn-lock", "btn-gather"].every((id) => getComputedStyle($(id)).display === "none");
    await fetch("guestresult", { method: "POST", body: `${fps() >= 10 && hidden && document.body.classList.contains("guest") ? "ok    " : "FAILED"} guest page: ${fps()} fps, controls hidden: ${hidden}, ${$("status").textContent}` });
    return;
  }
  try {
    localStorage.clear();
    $("stats").hidden || log.push("FAILED statistics visible");
    await until("automatic", (t) => t.includes("4:4:4") && !t.includes(" 0 fps"));
    set("set-color", "420");
    await until("economical", (t) => t.includes("4:2:0"));
    set("set-color", "full");
    await until("full", (t) => t.includes("4:4:4"));
    set("set-fps", "20");
    await until("20 fps", (t) => /, (18|19|20|21|22) fps/.test(t));
    set("set-fps", "0");
    await until("default fps", (t) => /, (5\d|6\d) fps/.test(t));
    set("set-mbit", "5");
    await sleep(2500);
    await until("5 Mbit/s", (t) => parseFloat(t.match(/([\d.]+) Mbit/)[1]) < 7);
    set("set-fit", "exact");
    await until("1:1", (t) => t.includes("1:1"));
    const r = $("screen").getBoundingClientRect();
    const ok = r.left % 1 === 0 && r.top % 1 === 0 && r.width === $("screen").width;
    if (!ok) fail++;
    log.push(`${ok ? "ok    " : "FAILED"} position ${r.left},${r.top} ${r.width}x${r.height}`);
    $("screen").dispatchEvent(new PointerEvent("pointerdown", { pointerType: "mouse", button: 5 }));
    if (!$("settings").hidden) { fail++; log.push("FAILED click into the picture does not close it"); }
    if (location.search.includes("audio")) { // something has to be playing on the server for this
      $("btn-stats").click();
      $("btn-audio").click();
      const line = () => ($("stats").textContent.match(/^Sound .*$/m) || ["no sound"])[0];
      for (let i = 0; i < 40 && !/age \d/.test(line()); i++) await sleep(250);
      log.push(line());
      const before = +(line().match(/dropouts (\d+)/) || [0, 0])[1];
      await sleep(12000);
      const a = line(), n = +(a.match(/dropouts (\d+)/) || [0, 99])[1] - before;
      const good = /age \d/.test(a) && n === 0;
      if (!good) fail++;
      log.push(`${good ? "ok    " : "FAILED"} ${a}  |  ${$("stats").textContent.match(/^Latency.*$/m)[0]}`);
    }
    { // mouse pointer: our own one with the mouse, a drawn one after a touch
      const check = async (name, test) => {
        for (let i = 0; i < 40 && !test(); i++) await sleep(50);
        const ok = test();
        if (!ok) fail++;
        log.push(`${ok ? "ok    " : "FAILED"} ${name}: ${getComputedStyle($("screen")).cursor.replace(/base64,[^"]+/, "…").slice(0, 120)}`);
      };
      const touch = (t, kind) => $("screen").dispatchEvent(new PointerEvent(t, { pointerType: kind, pointerId: 9, clientX: 300, clientY: 300 }));
      const c = $("cursor");
      if (c.naturalWidth === 0) log.push("-      pointer: Windows hides it right now, not tested");
      else {
      await check("own pointer", () => getComputedStyle($("screen")).cursor.includes("image-set") && c.hidden && c.complete && c.naturalWidth > 0);
      touch("pointermove", "touch");
      await check("drawn pointer", () => !c.hidden && getComputedStyle($("screen")).cursor === "none");
      log.push(`       ${c.style.width} wide, ${c.style.transform}`);
      touch("pointermove", "mouse");
      await check("own pointer again", () => c.hidden);
      }
      set("set-cursor", "video");
      await check("part of the video", () => getComputedStyle($("screen")).cursor === "none" && c.hidden);
      set("set-cursor", "direct");
    }
    if (!$("btn-mic").hidden) { // only with VB-CABLE
      const listen = async () => parseFloat(await (await fetch("listen", { method: "POST" })).text());
      const check = (name, ok, db) => { if (!ok) fail++; log.push(`${ok ? "ok    " : "FAILED"} ${name}: peak ${db}`); };
      let db = await listen();
      check("microphone off, Windows hears nothing", db < 30, db);
      $("btn-mic").click();
      for (let i = 0; i < 40 && $("btn-mic").getAttribute("aria-pressed") !== "true"; i++) await sleep(100);
      db = await listen();
      check("microphone on, Windows hears it", db > 1000, db);
      $("btn-mic").click();
      await sleep(500);
      db = await listen();
      check("microphone off again", db < 30, db);
    }
    { // manage panel
      const check = async (name, test, info = () => "") => {
        for (let i = 0; i < 80 && !test(); i++) await sleep(100);
        const ok = test();
        if (!ok) fail++;
        log.push(`${ok ? "ok    " : "FAILED"} ${name} ${info()}`);
      };
      $("btn-manage").click();
      await check("manage: connection listed", () => $("m-clients").textContent.includes("Disconnect"), () => $("m-clients").innerText.replace(/\n+/g, " | "));
      await check("settings closed", () => $("settings").hidden);
      $("m-share").click();
      await check("link created", () => $("m-link").value.includes("view?t=") && $("m-shares").textContent.includes("Revoke"));
      const guest = await (await fetch("guest", { method: "POST", body: new URL($("m-link").value).searchParams.get("t") })).text();
      if (!guest.startsWith("ok")) fail++;
      log.push(guest);
      [...$("m-shares").querySelectorAll("button")].pop().click();
      await check("link revoked", () => $("m-shares").textContent.includes("No active"), () => $("m-shares").textContent);
      $("m-rec").click();
      await check("recording is shown", () => $("rec").offsetWidth > 0 && !$("bar").contains($("rec")) && $("m-rec").textContent.startsWith("Stop"), () => $("m-rec-state").textContent);
      await sleep(2500);
      $("m-rec").click();
      await check("recording finished", () => $("rec").hidden && $("m-files").textContent.includes("Download"), () => $("m-files").innerText.replace(/\n+/g, " | "));
      const n = $("m-files").children.length, del = $("m-files").querySelector("button");
      del.click();
      await sleep(300);
      await check("delete asks first", () => del.textContent === "Really?");
      del.click();
      await check("recording deleted", () => $("m-files").children.length < n || $("m-files").textContent.includes("No recordings"));
      $("btn-manage").click();
      await check("panel closed", () => $("manage").hidden);
    }
    { // connection indicator, key combinations, screenshot
      const report = (name, ok, info = "") => { if (!ok) fail++; log.push(`${ok ? "ok    " : "FAILED"} ${name} ${info}`); };
      const { setupQuality } = await import("./quality.js");
      const good = { rtt: 2, maxGap: 30, percent: 100, decode: 8, queue: 0 };
      const judge = (...extra) => { const q = setupQuality(); let r; for (const e of extra) r = q.add({ ...good, ...e }); return `${r.level} ${r.cause}`.trim(); };
      const got = [judge({}, {}, {}), judge({}, { maxGap: 400 }, {}), judge({ rtt: 60 }, { rtt: 60 }), judge({ decode: 150 }, { queue: 20 }), judge({ percent: 35 }, { percent: 35, decode: 50 }, { decode: 50 })].join(", ");
      report("quality", got === "good, good, fair network, poor browser, poor network", got);
      for (let i = 0; i < 40 && !$("status").dataset.level; i++) await sleep(100);
      report("status line", !!$("status").dataset.level && /^\d+ ms$/.test($("status-ms").textContent), `${$("status-ms").textContent} (${$("status").dataset.level}) | ${$("status").title.replaceAll("\n", " | ")}`);

      const sent = [], send = WebSocket.prototype.send; // recorded only: nothing is really pressed
      WebSocket.prototype.send = function (d) { const m = typeof d === "string" ? JSON.parse(d) : {}; if (m.type === "key") sent.push((m.down ? "+" : "-") + m.code); else send.call(this, d); };
      try {
        $("btn-keys").click();
        report("key menu opens", !$("keys").hidden);
        $("btn-shot").click();
        report("only one menu at a time", $("keys").hidden && !$("shot").hidden);
        $("btn-keys").click();
        $("keys").querySelector('[data-keys="AltLeft Tab"]').click();
        report("Alt+Tab", sent.join(" ") === "+AltLeft +Tab -Tab -AltLeft" && $("keys").hidden, sent.join(" "));
      } finally { WebSocket.prototype.send = send; }

      { // touch as a trackpad: recorded only, nothing is really pressed
        const got = [], send = WebSocket.prototype.send;
        WebSocket.prototype.send = function (d) {
          const m = typeof d === "string" ? JSON.parse(d) : {};
          if (m.type === "mbtn") got.push((m.down ? "+" : "-") + m.b);
          else if (m.type === "mrel") got.push(m.dx > 0 ? "R" : "r");
          else if (m.type === "mabs") got.push("A");
          else if (m.type === "wheel") got.push("W");
          else send.call(this, d);
        };
        const s = $("screen");
        // Coordinates relative to the picture: with physical monitors it is shown at its own size in the middle of the window.
        const r0 = s.getBoundingClientRect(), X = (x) => r0.left + x - 200, Y = (y) => r0.top + y - 200;
        const t = (type, id, x, y) => s.dispatchEvent(new PointerEvent(type, { pointerType: "touch", pointerId: id, isPrimary: id === 21, clientX: X(x), clientY: Y(y), bubbles: true }));
        const swipe = async (id, x, y, dx) => { for (let i = 1; i <= 5; i++) { t("pointermove", id, x + dx * i / 5, y); await sleep(16); } };
        const take = () => [...new Set(got.splice(0))].join(" "); // repeated moves count once
        // Safari on iOS sends mouse events after each touch as well, they must not click a second time
        const m = (type, x, y) => s.dispatchEvent(new MouseEvent(type, { button: 0, clientX: X(x), clientY: Y(y), bubbles: true }));
        const tapAt = (x, y) => { t("pointerdown", 21, x, y); t("pointerup", 21, x, y); m("mousemove", x, y); m("mousedown", x, y); m("mouseup", x, y); };
        try {
          const pad = $("btn-touch").getAttribute("aria-pressed") === "true";
          t("pointerdown", 21, 300, 300); await swipe(21, 300, 300, 60); t("pointerup", 21, 360, 300); await sleep(400);
          const move = take();
          tapAt(300, 300);
          const early = got.length;
          await sleep(400);
          const tap = take();
          tapAt(300, 300); await sleep(80);
          t("pointerdown", 21, 300, 300); await swipe(21, 300, 300, 60); t("pointerup", 21, 360, 300); await sleep(400);
          const drag = got.splice(0).filter((x, i, a) => x !== a[i - 1]).join(" ");
          t("pointerdown", 21, 300, 300); t("pointerdown", 22, 340, 300); t("pointerup", 22, 340, 300); t("pointerup", 21, 300, 300); await sleep(400);
          const right = take();
          tapAt(300, 300); await sleep(80); tapAt(300, 300); await sleep(400);
          const double = got.splice(0).join(" ");
          report("trackpad: swipe moves without pressing", pad && move === "R", move);
          report("trackpad: tap clicks after a moment", early === 0 && tap === "+0 -0", `${early} then ${tap}`);
          report("trackpad: tap and move drags", drag === "+0 R -0", drag);
          report("trackpad: two-finger tap = right click", right === "+2 -2", right);
          report("trackpad: double tap = double click", double === "+0 -0 +0 -0", double);
          $("btn-touch").click();
          t("pointerdown", 21, 300, 300); await swipe(21, 300, 300, 60); t("pointerup", 21, 360, 300); await sleep(100);
          const direct = got.splice(0).filter((x, i, a) => x !== a[i - 1]).join(" ");
          report("direct touch drags at the finger", $("btn-touch").getAttribute("aria-pressed") === "false" && direct === "A +0 A -0", `${direct} | pressed=${$("btn-touch").getAttribute("aria-pressed")} canvas=${s.width}x${s.height} rect=${JSON.stringify(s.getBoundingClientRect())} state=${$("status").dataset.state}`);
          $("btn-touch").click();
          report("trackpad saved", JSON.parse(localStorage.getItem("winstream.settings")).touch === "trackpad");
        } finally { WebSocket.prototype.send = send; }
      }

      const click = HTMLAnchorElement.prototype.click, create = URL.createObjectURL;
      let blob = null;
      URL.createObjectURL = (b) => create.call(URL, blob = b);
      let file = null, copied = null;
      HTMLAnchorElement.prototype.click = function () { file = { name: this.download, href: this.href }; };
      $("shot-save").click();
      for (let i = 0; i < 150 && !file; i++) await sleep(100);
      HTMLAnchorElement.prototype.click = click;
      URL.createObjectURL = create;
      const size = async (blob) => { const b = await createImageBitmap(blob); return `${b.width}x${b.height}`; };
      const want = `${$("screen").width}x${$("screen").height}`;
      const saved = file ? await size(blob) : "none";
      report("screenshot saved", saved === want && /^winstream-\d{4}-\d\d-\d\d_\d\d-\d\d-\d\d\.png$/.test(file.name), `${file && file.name} ${saved}`);
      Object.defineProperty(navigator.clipboard, "write", { configurable: true, value: async ([i]) => { copied = await size(await i.getType("image/png")); } });
      $("shot-copy").click();
      for (let i = 0; i < 150 && !copied; i++) await sleep(100);
      delete navigator.clipboard.write;
      report("screenshot copied", copied === want, copied);
    }
    { // menu: can be dragged to all four edges, is remembered, stays inside the window
      const report = (name, ok, info = "") => { if (!ok) fail++; log.push(`${ok ? "ok    " : "FAILED"} ${name} ${info}`); };
      const bar = $("bar"), handle = $("handle"), W = innerWidth, H = innerHeight;
      const box = (el) => { const r = el.getBoundingClientRect(); return [r.left, r.top, r.right, r.bottom].map(Math.round); };
      const inside = ([l, t, r, b]) => l >= -1 && t >= -1 && r <= W + 1 && b <= H + 1; // the closed tab overlaps the border of the menu by 1 px
      handle.setPointerCapture = () => {}; // there is no real pointer
      const ev = (type, x, y) => handle.dispatchEvent(new PointerEvent(type, { pointerId: 9, button: 0, clientX: x, clientY: y, bubbles: true }));
      const drag = (x, y) => { const h = box(handle); ev("pointerdown", h[0] + 5, h[1] + 5); ev("pointermove", (x + h[0]) / 2, (y + h[1]) / 2); ev("pointermove", x, y); ev("pointerup", x, y); handle.click(); };
      bar.style.transition = "none";
      await sleep(100);
      const first = box(handle);
      report("menu starts on the left in the middle", document.body.dataset.menu === "left" && inside(first) && first[0] <= 0 && Math.abs((first[1] + first[3]) / 2 - H / 2) < 2, first);
      for (const [side, x, y] of [["right", W - 3, 200], ["top", 300, 2], ["bottom", W - 1, H], ["left", 1, 5], ["right", W, H - 1]]) {
        drag(x, y);
        await sleep(50);
        const closed = box(handle), still = !bar.classList.contains("open");
        handle.click();
        await sleep(50);
        const b = box(bar), h = box(handle), saved = JSON.parse(localStorage.getItem("winstream.menu") || "{}").side;
        const at = side === "left" || side === "right" ? (closed[1] + closed[3]) / 2 - y : (closed[0] + closed[2]) / 2 - x;
        report(`menu dragged to ${side}`, document.body.dataset.menu === side && saved === side && still && inside(closed) && inside(b) && inside(h) && Math.abs(at) <= 25, `tab ${closed} open ${b}`);
        handle.click();
      }
      handle.click();
      $("btn-settings").click();
      const s = box($("settings")), hb = box(handle), bb = box(bar);
      report("settings next to the open menu", s[2] <= hb[0] && s[2] <= bb[0], `${s} | ${hb}`);
      $("btn-settings").click();
      handle.click();
      bar.style.transition = "";
      delete handle.setPointerCapture;
      const pic = box($("stage"));
      report("picture area fills the window", pic.join() === [0, 0, W, H].join(), pic);
      const dot = handle.querySelector(".dot"), seen = () => getComputedStyle(dot).display !== "none";
      const s0 = $("status").dataset.level;
      $("status").dataset.level = "good";
      const calm = !seen();
      $("status").dataset.level = "poor";
      report("bad connection shows on the closed menu", calm && seen(), getComputedStyle(dot).backgroundColor);
      $("status").dataset.level = s0;
    }
    { // tab in the background: pictures stop and return when coming back
      const hide = (v) => { Object.defineProperty(document, "hidden", { configurable: true, get: () => v }); document.dispatchEvent(new Event("visibilitychange")); };
      const waitFps = async (name, test) => {
        const t = performance.now();
        const fps = () => +($("stats").textContent.match(/^fps +(\d+)/m) || [0, -1])[1];
        while (!test(fps()) && performance.now() - t < 20000) await sleep(50);
        const ok = test(fps());
        if (!ok) fail++;
        log.push(`${ok ? "ok    " : "FAILED"} ${name}: ${fps()} fps after ${((performance.now() - t) / 1000).toFixed(1)} s`);
      };
      hide(true);
      await waitFps("in the background", (f) => f === 0);
      await sleep(12000); // the encoder stops 10 s after the last viewer
      hide(false);
      await waitFps("visible again", (f) => f > 40);
    }
    localStorage.clear();
  } catch (e) { fail++; log.push(`FAILED ${e.stack}`); }
  log.push(fail ? `${fail} FAILED` : "ALL OK");
  await fetch("uitest", { method: "POST", body: log.join("\n") });
})();
