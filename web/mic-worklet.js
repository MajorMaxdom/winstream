// Collects the microphone in pieces of 20 ms: 48 kHz, mono, 16 bit. The browser decides on its own sample rate
// (Firefox cannot connect a microphone to a context with a different rate), so it is converted here.
const RATE = 48000, PIECE = 960;

class Mic extends AudioWorkletProcessor {
  constructor() {
    super();
    this.out = new Int16Array(PIECE);
    this.n = 0;
    this.pos = 0; // read position, relative to the current block; -1..0 lies between the previous and this block
    this.last = 0;
  }
  process([input]) {
    const x = input[0];
    if (!x) return true;
    const step = sampleRate / RATE;
    for (; this.pos < x.length - 1; this.pos += step) {
      const i = Math.floor(this.pos), f = this.pos - i;
      const a = i < 0 ? this.last : x[i];
      const v = a + (x[i + 1] - a) * f;
      this.out[this.n++] = Math.max(-1, Math.min(1, v)) * 32767;
      if (this.n === PIECE) {
        this.port.postMessage(this.out.buffer, [this.out.buffer]);
        this.out = new Int16Array(PIECE);
        this.n = 0;
      }
    }
    this.pos -= x.length;
    this.last = x[x.length - 1];
    return true;
  }
}
registerProcessor("winstream-mic", Mic);
