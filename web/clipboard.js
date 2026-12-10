// Clipboard (text, images, files) between browser and Windows, see docs/protocol.md.
//
// Windows -> browser: the server reports every change. Only the window with the focus writes it to the local
// clipboard. Firefox only allows that shortly after a user action, otherwise it is made up for with the next one.
// Browser -> Windows: when pasting (Ctrl+V). Only what was newly copied locally is sent. Otherwise the Windows
// clipboard would be overwritten without need (formatting, files).
// Images use HTTP as PNG (/clip), so that they do not hold up the video stream in the WebSocket.
// So do files (/files). A browser is not allowed to put files into the local clipboard: that is what the
// download button is for.

const MAX_TEXT = 1000000; // like clipboard.MaxText in the server
const MAX_PNG = 32 * 1024 * 1024; // like clipboard.MaxPNG
const norm = (s) => s.replace(/\r\n/g, "\n");
const PATHS = /^(?:(?:file:\/\/)?\/[^\n]*(?:\r?\n|$))+$/;

// Returns the image as PNG and a key over its pixels. The file itself is no good for comparing:
// browsers encode images again when copying.
async function readImage(blob) {
  const bmp = await createImageBitmap(blob);
  const c = new OffscreenCanvas(bmp.width, bmp.height);
  const ctx = c.getContext("2d", { willReadFrequently: true });
  ctx.drawImage(bmp, 0, 0);
  bmp.close();
  const px = ctx.getImageData(0, 0, c.width, c.height).data;
  const sum = new Uint8Array(await crypto.subtle.digest("SHA-256", px));
  const png = blob.type === "image/png" ? blob : await c.convertToBlob({ type: "image/png" });
  return { png, key: `\u0000img:${c.width}x${c.height}:${sum.join(",")}` };
}

export function setupClipboard({ send, toast, onFiles }) {
  let local = null; // content of the local clipboard as far as known: text or the key of an image
  let remote = null; // the same for Windows
  let pending = null; // function that makes up for the writing with the next user action
  let gen = 0; // counts the server's messages: outdated images are dropped
  let upload = null; // running transfer of an image to Windows
  let filesText = null; // text that file managers add to copied files (the paths)
  // Dragged files are only in Windows, locally the old content stays. The next Ctrl+V should paste them and not send
  // the old content to Windows but only remember it.
  let dropped = false;

  // All winstream windows of this browser share one local clipboard.
  const others = "BroadcastChannel" in window ? new BroadcastChannel("winstream-clipboard") : null;
  if (others) others.onmessage = (e) => { local = e.data; };
  function setLocal(key) {
    local = key;
    if (others) others.postMessage(key);
  }

  async function writeLocal(key, write) {
    const mine = gen;
    const attempt = async () => {
      try {
        await write();
        if (pending === attempt) pending = null;
        setLocal(key);
      } catch {
        if (document.hasFocus() && gen === mine) pending = attempt;
      }
    };
    await attempt();
  }
  const retry = () => { if (pending) pending(); };
  window.addEventListener("keydown", retry);
  window.addEventListener("mouseup", retry);
  // After a change of windows something newer may have been copied locally: do not overwrite it any more.
  window.addEventListener("blur", () => { pending = null; dropped = false; });

  function textToServer(raw, adopt) {
    const text = norm(raw);
    if (text.length > MAX_TEXT || text === local) return;
    setLocal(text);
    pending = null;
    if (adopt || text === remote) return;
    remote = text;
    send({ type: "clip", text });
  }

  async function imageToServer(blob, adopt) {
    if (blob.size > MAX_PNG) return;
    const { png, key } = await readImage(blob);
    if (key === local || png.size > MAX_PNG) return;
    pending = null;
    if (!adopt && key !== remote) {
      const r = await fetch("clip", { method: "POST", headers: { "Content-Type": "image/png" }, body: png });
      if (!r.ok) throw new Error(`image not accepted (${r.status})`);
      remote = key;
    }
    setLocal(key);
  }

  // Result: true if the files are in the Windows clipboard.
  function filesToServer(files, { drop = false, adopt = false }) {
    const key = `\u0000files:${files.map((f) => `${f.name}|${f.size}|${f.lastModified}`).join("/")}`;
    if (!drop && (adopt || key === local || key === remote)) { // nothing to transfer
      setLocal(key);
      return null;
    }
    const what = files.length === 1 ? files[0].name : `${files.length} files`;
    const form = new FormData();
    for (const f of files) form.append("f", f, f.name);
    return new Promise((resolve) => {
      const x = new XMLHttpRequest(); // fetch does not report progress
      const show = (p) => toast(`Sending ${what} … ${p} %`, 0);
      x.upload.onprogress = (e) => { if (e.lengthComputable) show(Math.floor((e.loaded / e.total) * 100)); };
      x.onload = () => {
        const ok = x.status === 204;
        if (ok) {
          if (drop) dropped = true;
          else setLocal(key);
          remote = key;
          pending = null;
        }
        toast(ok ? `${what}: ready, paste in Windows with Ctrl+V` : `${what}: transfer rejected (${x.status})`, ok ? 4000 : 8000);
        resolve(ok);
      };
      // Folders end up here too: browsers cannot read them this way.
      x.onerror = () => {
        toast(`${what}: transfer failed. Please pack folders as ZIP first.`, 8000);
        resolve(false);
      };
      x.open("POST", "files");
      x.send(form);
      show(0);
    });
  }

  // Pass the local content to Windows if it is new. Text comes first (for example cells from spreadsheets).
  // For images a promise is returned that ends after the transfer.
  function toServer({ text, image, files }) {
    if (text && !(files && files.length) && norm(text) === filesText) return null; // only the paths of files that are already known
    const adopt = dropped;
    if (text || image || (files && files.length)) dropped = false;
    if (files && files.length) {
      filesText = text ? norm(text) : null;
      const p = filesToServer(files, { adopt });
      return p ? { files: true, done: p } : null;
    }
    filesText = null;
    if (text) {
      textToServer(text, adopt);
      return upload && { done: upload };
    }
    if (image) {
      const p = (upload || Promise.resolve()).then(() => imageToServer(image, adopt))
        .catch((e) => console.warn("clipboard:", e))
        .finally(() => { if (upload === p) upload = null; });
      upload = p;
    }
    return upload && { done: upload };
  }

  async function pull(auto) {
    if (!navigator.clipboard.read) return toServer({ text: await navigator.clipboard.readText() });
    for (const item of await navigator.clipboard.read()) {
      if (item.types.includes("text/plain")) {
        const text = await (await item.getType("text/plain")).text();
        // Copied files are only visible as paths here. Only Ctrl+V delivers the actual files.
        if (auto && PATHS.test(text.trim())) return null;
        if (text) return toServer({ text });
      }
      const type = item.types.find((t) => t.startsWith("image/"));
      if (type) return toServer({ image: await item.getType(type) });
    }
  }

  // Chrome with permission: synchronize right when coming back, then right-click > Paste works too.
  window.addEventListener("focus", async () => {
    try {
      const p = await navigator.permissions.query({ name: "clipboard-read" });
      if (p.state === "granted") await pull(true);
    } catch { /* Firefox does not know this permission */ }
  });

  async function imageFromServer(seq) {
    const mine = gen;
    const r = await fetch(`clip?seq=${seq}`, { cache: "no-store" });
    if (!r.ok) return; // something else was copied meanwhile
    const { png, key } = await readImage(await r.blob());
    if (gen !== mine || !document.hasFocus()) return;
    remote = key;
    await writeLocal(key, () => navigator.clipboard.write([new ClipboardItem({ "image/png": png })]));
  }

  return {
    toServer,
    dropFiles: (files) => filesToServer(files, { drop: true }),
    pull, // button: works without Ctrl+V too. The browser may ask first.
    onServer(m) {
      gen++;
      pending = null;
      if (!m.own) dropped = false;
      onFiles(m.files && !m.own ? { count: m.files, name: m.name, seq: m.seq } : null);
      if (m.files) {
        if (!m.own) remote = null;
        return;
      }
      remote = m.image ? null : m.text; // only whoever has loaded an image knows its key
      if (m.own || !document.hasFocus()) return;
      if (m.text) writeLocal(m.text, () => navigator.clipboard.writeText(m.text));
      else if (m.image) imageFromServer(m.image).catch((e) => console.warn("clipboard:", e));
    },
  };
}
