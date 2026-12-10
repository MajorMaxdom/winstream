// "Manage" panel: connections, view-only links, recordings, restart. Talks to /api (docs/protocol.md).

const REFRESH_MS = 2000;
const KEY_SOUND = "winstream.recordSound"; // "0" = record without sound

function el(tag, props = {}, ...children) {
  const e = Object.assign(document.createElement(tag), props);
  e.append(...children);
  return e;
}

const mb = (n) => (n >= 1e9 ? `${(n / 1e9).toFixed(1)} GB` : `${Math.max(1, Math.round(n / 1e6))} MB`);
const clock = (s) => [s / 3600, (s / 60) % 60, s % 60].map((v) => String(Math.floor(v)).padStart(2, "0")).join(":");

async function api(method, path, body) {
  const r = await fetch(`api/${path}`, { method, headers: body ? { "Content-Type": "application/json" } : {}, body: body && JSON.stringify(body), cache: "no-store" });
  if (!r.ok) throw new Error((await r.text()).trim() || `Error ${r.status}`);
  return r.headers.get("Content-Type")?.includes("json") ? r.json() : null;
}

export function setupManage({ panel, button, toast, screen }) {
  const $ = (id) => document.getElementById(id);
  let timer = 0, last = "";

  // Destructive buttons ask once more: the first click arms them for a few seconds.
  function confirmClick(b, question, action) {
    const label = b.textContent;
    let armed = 0;
    b.addEventListener("click", () => {
      if (!armed) {
        b.textContent = question;
        b.classList.add("armed");
        armed = setTimeout(() => { armed = 0; b.textContent = label; b.classList.remove("armed"); }, 4000);
        return;
      }
      clearTimeout(armed);
      armed = 0;
      b.textContent = label;
      b.classList.remove("armed");
      run(action);
    });
  }

  async function run(action) {
    try { await action(); } catch (e) { toast(e.message, 5000); }
    refresh();
  }

  const row = (text, detail, ...buttons) => el("li", {}, el("span", { textContent: text, title: text }), el("small", { textContent: detail }), ...buttons);
  const act = (text, action) => el("button", { textContent: text, onclick: () => run(action) });
  function fill(list, rows, empty) {
    list.replaceChildren(...(rows.length ? rows : [el("li", { className: "empty", textContent: empty })]));
  }

  function render(s) {
    // Rebuilding a list under the mouse would swallow clicks, so only do it when something has changed.
    const key = JSON.stringify([s.clients.map((c) => [c.id, c.audio, c.mic, c.paused, c.window]), s.shares, s.recordings.map((f) => f.name), s.recording.active, s.can_share, s.can_restart]);
    $("m-rec-state").textContent = s.recording.active ? `Screen ${s.recording.screen}, ${clock(s.recording.seconds)}` : `${mb(s.recording.free_bytes)} free`;
    if (key === last) return;
    last = key;
    fill($("m-clients"), s.clients.map((c) => row(`${c.browser}${c.guest ? " (view only)" : ""}`,
      `${c.address}, screen ${c.screen}${c.audio ? ", sound" : ""}${c.mic ? ", microphone" : ""}${c.paused ? ", in background" : ""}`,
      act("Disconnect", () => api("POST", `clients/${c.id}/disconnect`)))), "Nobody is connected");
    fill($("m-shares"), s.shares.map((x) => row(`Screen ${x.screen + 1}`, `until ${new Date(x.expires).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })}`,
      act("Revoke", () => api("DELETE", `shares/${x.id}`)))), s.can_share ? "No active links" : "Needs a password (scripts/set-password.ps1)");
    $("m-share").disabled = $("m-signout").disabled = $("m-signout-all").disabled = !s.can_share; // all need a password
    $("m-rec").textContent = s.recording.active ? "Stop recording" : "Start recording";
    $("m-rec").dataset.on = String(s.recording.active);
    $("m-rec-sound").disabled = s.recording.active;
    if (s.recording.active) $("m-rec-sound").checked = s.recording.sound;
    fill($("m-files"), s.recordings.map((f, i) => {
      const busy = s.recording.active && i === 0;
      const del = el("button", { textContent: "Delete", disabled: busy });
      confirmClick(del, "Really?", () => api("DELETE", `recordings/${f.name}`));
      const get = el("a", { textContent: "Download", href: `api/recordings/${f.name}`, download: f.name });
      return row(f.name.replace(/^winstream-|\.mp4$/g, "").replace("_", " "), busy ? "recording…" : mb(f.size), ...(busy ? [] : [get, del]));
    }), "No recordings yet");
    $("m-restart").disabled = $("m-reboot").disabled = !s.can_restart;
  }

  async function refresh() {
    clearTimeout(timer);
    if (panel.hidden) return;
    try { render(await api("GET", "status")); } catch { /* disconnected: the status line says so */ }
    if (!panel.hidden) timer = setTimeout(refresh, REFRESH_MS);
  }

  $("m-share").addEventListener("click", () => run(async () => {
    const r = await api("POST", "shares", { screen: screen(), minutes: +$("m-share-time").value });
    const url = new URL(r.path, location.href).href;
    const out = $("m-link");
    out.hidden = false;
    out.value = url;
    out.select();
    try {
      await navigator.clipboard.writeText(url);
      toast("Link copied. It only works in your network.", 4000);
    } catch { toast("Copy the link from the field.", 4000); }
  }));
  $("m-rec-sound").checked = localStorage.getItem(KEY_SOUND) !== "0";
  $("m-rec-sound").addEventListener("change", () => localStorage.setItem(KEY_SOUND, $("m-rec-sound").checked ? "1" : "0"));
  $("m-rec").addEventListener("click", () => run(async () => {
    $("m-rec").disabled = true; // stopping waits until the file is complete
    try { await api("POST", "recording", { on: $("m-rec").dataset.on !== "true", screen: screen(), sound: $("m-rec-sound").checked }); } finally { $("m-rec").disabled = false; }
  }));
  confirmClick($("m-restart"), "Restart now?", async () => {
    await api("POST", "restart", { target: "winstream" });
    toast("winstream is restarting…", 5000);
  });
  confirmClick($("m-reboot"), "Reboot now?", async () => {
    await api("POST", "restart", { target: "windows" });
    toast("Windows is restarting, the picture returns by itself…", 20000);
  });

  $("m-signout").addEventListener("click", () => run(async () => {
    await api("POST", "signout", { all: false });
    location.reload();
  }));
  confirmClick($("m-signout-all"), "Sign out everywhere?", async () => {
    await api("POST", "signout", { all: true });
    location.reload();
  });
  confirmClick($("m-leave"), "Lock now?", () => api("POST", "leave"));

  function toggle(open) {

    panel.hidden = !open;
    button.setAttribute("aria-pressed", String(open));
    if (open) {
      last = "";
      $("m-link").hidden = true; // the secret part of a link is shown only once
      refresh();
    }
  }
  button.addEventListener("click", () => toggle(panel.hidden));
  return { close: () => { if (!panel.hidden) toggle(false); } };
}
