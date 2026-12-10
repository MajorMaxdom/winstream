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
    log.push(`FEHLER ${name}: ${now()}`);
  };
  const set = (id, v) => { $(id).value = v; $(id).dispatchEvent(new Event("change")); };
  if (document.readyState !== "complete") await new Promise((r) => addEventListener("load", r, { once: true }));
  if (location.search.includes("shot")) { now(); return; }
  try {
    localStorage.clear();
    $("stats").hidden || log.push("FEHLER Statistik sichtbar");
    await until("Automatisch", (t) => t.includes("4:4:4") && !t.includes(" 0 fps"));
    set("set-color", "420");
    await until("Sparsam", (t) => t.includes("4:2:0"));
    set("set-color", "full");
    await until("Voll", (t) => t.includes("4:4:4"));
    set("set-fps", "20");
    await until("20 fps", (t) => /, (18|19|20|21|22) fps/.test(t));
    set("set-fps", "0");
    await until("Standard-fps", (t) => /, (5\d|6\d) fps/.test(t));
    set("set-mbit", "5");
    await sleep(2500);
    await until("5 Mbit/s", (t) => parseFloat(t.match(/([\d.]+) Mbit/)[1]) < 7);
    set("set-fit", "exact");
    await until("1:1", (t) => t.includes("1:1"));
    const r = $("screen").getBoundingClientRect();
    const ok = r.left % 1 === 0 && r.top % 1 === 0 && r.width === $("screen").width;
    if (!ok) fail++;
    log.push(`${ok ? "ok    " : "FEHLER"} Lage ${r.left},${r.top} ${r.width}x${r.height}`);
    $("screen").dispatchEvent(new MouseEvent("mousedown", { button: 5 }));
    if (!$("settings").hidden) { fail++; log.push("FEHLER Klick ins Bild schließt nicht"); }
    localStorage.clear();
  } catch (e) { fail++; log.push(`FEHLER ${e.stack}`); }
  log.push(fail ? `${fail} FEHLER` : "ALLE OK");
  await fetch("uitest", { method: "POST", body: log.join("\n") });
})();
