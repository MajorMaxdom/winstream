// Microphone: browser -> virtual sound card in Windows. Never starts by itself, only with a click, and survives a
// lost connection. The browser removes echo, so that Windows does not hear its own sound again.
const MSG_MIC = 1;
const MAX_WAITING = 50000; // bytes; a slow connection drops sound instead of delaying mouse and keyboard

export function setupMic({ getSocket, send, onChange, toast }) {
  let stream = null, ctx = null, starting = false;
  const open = () => getSocket()?.readyState === WebSocket.OPEN;

  function stop(tell = true) {
    if (stream) for (const t of stream.getTracks()) t.stop();
    if (ctx) ctx.close();
    const was = !!stream;
    stream = ctx = null;
    if (was && tell && open()) send({ type: "mic", down: false });
    onChange(false);
  }

  async function start() {
    if (starting) return;
    starting = true;
    try {
      stream = await navigator.mediaDevices.getUserMedia({ audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true, autoGainControl: true } });
      ctx = new AudioContext({ latencyHint: "interactive" });
      await ctx.audioWorklet.addModule("mic-worklet.js");
      const node = new AudioWorkletNode(ctx, "winstream-mic", { numberOfOutputs: 0 });
      node.port.onmessage = (e) => {
        const ws = getSocket();
        if (!open() || ws.bufferedAmount > MAX_WAITING) return;
        const msg = new Uint8Array(1 + e.data.byteLength);
        msg[0] = MSG_MIC;
        msg.set(new Uint8Array(e.data), 1);
        ws.send(msg);
      };
      ctx.createMediaStreamSource(stream).connect(node);
      stream.getTracks()[0].onended = () => stop(); // unplugged or permission withdrawn
      if (open()) send({ type: "mic", down: true });
      onChange(true);
    } catch (e) {
      stop();
      toast(e.name === "NotAllowedError" ? "The browser does not allow the microphone." : e.name === "NotFoundError" ? "No microphone found." : `Microphone: ${e.message}`, 5000);
    } finally { starting = false; }
  }

  return {
    toggle: () => (stream ? stop() : start()),
    onOpen: () => { if (stream) send({ type: "mic", down: true }); }, // after every new connection
    stop: () => { if (stream) stop(); },
    onEnded(text) { // the server has stopped it
      stop(false);
      toast(text, 5000);
    },
  };
}
