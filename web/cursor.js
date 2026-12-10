// Mouse pointer: the server sends the shape, the browser shows it as its own pointer. So it follows the hand at once
// instead of with the next video picture. Where there is no pointer of our own (captured mouse, touch, view-only), an
// image on top of the video draws the position reported by the server.

const IMAGE_SET = CSS.supports("cursor", 'image-set(url("a.png") 1.5dppx) 1 1, auto');

export function setupCursor({ canvas, overlay, fullSize, send }) {
  let shape = null; // {png, w, h, x, y}; null = no shape yet, {w: 0} = invisible
  let pos = null;
  let direct = false; // the server leaves the pointer out of the video
  let follow = false; // request the position and draw it

  // Place of the picture in the window (object-fit: contain) and CSS pixels per Windows pixel.
  function geometry() {
    const r = canvas.getBoundingClientRect(), s = fullSize();
    if (!s.w || !s.h) return null;
    const scale = Math.min(r.width / s.w, r.height / s.h);
    return { scale, left: canvas.offsetLeft + (r.width - s.w * scale) / 2, top: canvas.offsetTop + (r.height - s.h * scale) / 2, w: s.w, h: s.h };
  }

  function apply() {
    const g = geometry();
    const visible = direct && shape && shape.w > 0 && g;
    overlay.hidden = !(visible && follow && pos);
    if (!overlay.hidden) {
      overlay.style.width = `${shape.w * g.scale}px`;
      overlay.style.height = `${shape.h * g.scale}px`;
      overlay.style.transform = `translate(${g.left + (pos.x * (g.w - 1) - shape.x) * g.scale}px, ${g.top + (pos.y * (g.h - 1) - shape.y) * g.scale}px)`;
    }
    // Without image-set (old browsers) in Windows pixels: a little too large, but works correctly.
    const k = IMAGE_SET ? g && g.scale : 1;
    const css = !visible || follow ? "none"
      : `${IMAGE_SET ? `image-set(url("${shape.png}") ${(1 / k).toFixed(4)}dppx)` : `url("${shape.png}")`} ${Math.round(shape.x * k)} ${Math.round(shape.y * k)}, default`;
    if (canvas.style.cursor !== css) canvas.style.cursor = css;
  }

  return {
    onShape(m) {
      shape = { png: m.png ? `data:image/png;base64,${m.png}` : "", w: m.w || 0, h: m.h || 0, x: m.x || 0, y: m.y || 0 };
      if (shape.png) overlay.src = shape.png;
      apply();
    },
    onPos(m) {
      pos = m;
      apply();
    },
    setDirect(on) {
      direct = on;
      apply();
    },
    setFollow(on) {
      if (follow === on) return;
      follow = on;
      pos = null;
      send({ type: "cursorpos", down: on });
      apply();
    },
    // After connecting the server does not know the wish yet.
    onOpen() { if (follow) send({ type: "cursorpos", down: true }); },
    layout: apply,
  };
}
