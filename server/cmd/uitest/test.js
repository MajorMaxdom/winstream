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
  if (document.readyState !== "complete") await new Promise((r) => addEventListener("load", r, { once: true }));
  if (location.search.includes("shot")) { (location.search.includes("manage") ? $("btn-manage") : $("btn-settings")).click(); return; }
  if (location.search.includes("freeze")) {
    const state = async (want) => {
      const t = performance.now();
      while ($("status").dataset.state !== want && performance.now() - t < 25000) await sleep(50);
      const ok = $("status").dataset.state === want;
      if (!ok) fail++;
      log.push(`${ok ? "ok    " : "FAILED"} ${want} after ${((performance.now() - t) / 1000).toFixed(1)} s`);
    };
    await state("live");
    await sleep(2000);
    await fetch("freeze", { method: "POST" });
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
    $("screen").dispatchEvent(new MouseEvent("mousedown", { button: 5 }));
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
      await check("recording is shown", () => !$("rec").hidden && $("m-rec").textContent.startsWith("Stop"), () => $("m-rec-state").textContent);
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
