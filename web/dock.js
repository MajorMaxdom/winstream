// Menu at the edge of the window: its tab can be dragged along all four edges. The browser remembers the place.

const KEY = "winstream.menu";
const SIDES = ["left", "right", "top", "bottom"];
const TAB = 48; // length of the tab, like in style.css
const DRAG = 6; // px, less is a click

const clamp = (v, lo, hi) => Math.min(Math.max(v, lo), hi);

export function setupDock(bar, handle) {
  let side = "left", pos = 0.5; // pos = place of the tab along the edge, 0 to 1

  function load() {
    try {
      const s = JSON.parse(localStorage.getItem(KEY) || "{}");
      side = SIDES.includes(s.side) ? s.side : "left";
      pos = Number.isFinite(s.pos) ? clamp(s.pos, 0, 1) : 0.5;
    } catch { /* then the place it had */ }
    place();
  }

  // The menu stays inside the window, the tab stays where it was put. A menu longer than the window moves
  // along with the tab, so that both ends can be reached.
  function place() {
    document.body.dataset.menu = side;
    const flat = side === "top" || side === "bottom";
    const view = flat ? innerWidth : innerHeight;
    const len = flat ? bar.offsetWidth : bar.offsetHeight;
    const rest = view - len;
    const start = Math.round(rest < 0 ? rest * pos : clamp(pos * view - len / 2, 0, rest));
    const tab = Math.round(clamp(pos * view - TAB / 2, Math.max(start, 0), Math.min(start + len, view) - TAB) - start);
    bar.style.setProperty("--start", `${start}px`);
    bar.style.setProperty("--tab", `${tab}px`);
  }

  let from = null, dragged = false;
  handle.addEventListener("pointerdown", (e) => {
    if (e.button !== 0) return;
    from = { x: e.clientX, y: e.clientY };
    dragged = false;
    handle.setPointerCapture(e.pointerId);
  });
  handle.addEventListener("pointermove", (e) => {
    if (!from) return;
    if (!dragged && Math.hypot(e.clientX - from.x, e.clientY - from.y) < DRAG) return;
    dragged = true;
    bar.classList.add("dragging");
    const x = clamp(e.clientX, 0, innerWidth), y = clamp(e.clientY, 0, innerHeight);
    const dist = { left: x, right: innerWidth - x, top: y, bottom: innerHeight - y };
    side = SIDES.reduce((a, b) => (dist[b] < dist[a] ? b : a));
    pos = side === "top" || side === "bottom" ? x / innerWidth : y / innerHeight;
    place();
  });
  const end = () => {
    if (!from) return;
    from = null;
    bar.classList.remove("dragging");
    if (dragged) localStorage.setItem(KEY, JSON.stringify({ side, pos: +pos.toFixed(4) }));
  };
  handle.addEventListener("pointerup", end);
  handle.addEventListener("pointercancel", end);
  handle.addEventListener("click", () => {
    if (!dragged) bar.classList.toggle("open");
    dragged = false;
  });

  new ResizeObserver(place).observe(bar); // buttons come and go
  window.addEventListener("resize", place);
  document.addEventListener("fullscreenchange", load); // may have been moved in another window
  document.addEventListener("webkitfullscreenchange", load);
  load();
}
