// Spielt den dekodierten Ton mit kleinem Puffer. Server und Soundkarte laufen nie exakt gleich schnell:
// Der Füllstand wird über eine unhörbar kleine Änderung der Geschwindigkeit (höchstens 0,5 %) gehalten.
const MIN_TARGET = 0.04, MAX_TARGET = 0.2; // Sekunden
const TOO_FULL = 0.06; // so weit über dem Ziel: Rückstand überspringen statt langsam abbauen

class Player extends AudioWorkletProcessor {
  constructor() {
    super();
    this.blocks = []; // {ch: [links, rechts], ts}
    this.pos = 0; // Leseposition im ersten Block (mit Nachkommastellen)
    this.frames = 0; // Frames in blocks
    this.target = MIN_TARGET;
    this.playing = false;
    this.emptyAt = -1;
    this.level = 0; // geglätteter Füllstand in Sekunden
    this.peak = 0;
    this.underruns = 0;
    this.calls = 0;
    this.port.onmessage = (e) => this.push(e.data);
  }

  push(b) {
    if (this.emptyAt >= 0 && currentTime - this.emptyAt < 0.3) {
      // Leergelaufen, obwohl der Ton weiterging: mehr Vorrat halten. (Nach Stille sendet der Server einfach nichts.)
      this.underruns++;
      this.target = Math.min(this.target + 0.02, MAX_TARGET);
    }
    this.emptyAt = -1;
    this.blocks.push(b);
    this.frames += b.ch[0].length;
    while (this.blocks.length > 1 && this.buffered() > this.target + TOO_FULL) this.drop();
  }

  buffered() { return (this.frames - this.pos) / sampleRate; }

  drop() {
    this.frames -= this.blocks[0].ch[0].length;
    this.pos = Math.max(0, this.pos - this.blocks[0].ch[0].length);
    this.blocks.shift();
  }

  process(_, [out]) {
    const n = out[0].length;
    if (!this.playing && this.buffered() >= this.target) {
      while (this.blocks.length > 1 && this.buffered() > this.target + 0.01) this.drop();
      this.playing = true;
      this.level = this.buffered();
    }
    if (this.playing) {
      this.level += (this.buffered() - this.level) * 0.01;
      const off = this.level - this.target;
      let rate = 1;
      if (Math.abs(off) > 0.015) rate = 1 + Math.max(-0.005, Math.min(0.005, off * 0.1));
      else this.pos = Math.round(this.pos); // genau auf den Abtastwerten: keine Interpolation
      for (let i = 0; i < n; i++) {
        while (this.blocks.length && this.pos >= this.blocks[0].ch[0].length) this.drop();
        if (!this.blocks.length) {
          this.playing = false;
          this.pos = 0;
          this.emptyAt = currentTime;
          break;
        }
        const k = Math.floor(this.pos), f = this.pos - k, a = this.blocks[0], len = a.ch[0].length;
        for (let c = 0; c < 2; c++) {
          const x = a.ch[c][k];
          const y = f === 0 ? x : k + 1 < len ? a.ch[c][k + 1] : this.blocks[1] ? this.blocks[1].ch[c][0] : x;
          const v = x + (y - x) * f;
          if (out[c]) out[c][i] = v;
          if (v > this.peak) this.peak = v;
        }
        this.pos += rate;
      }
    }
    if (++this.calls % 188 === 0) { // etwa alle 0,5 s
      const b = this.blocks[0];
      this.port.postMessage({
        buffered: this.buffered(), target: this.target, peak: this.peak, underruns: this.underruns,
        ts: this.playing && b ? b.ts + (this.pos / sampleRate) * 1e6 : null,
      });
      this.peak = 0;
      if (this.calls % 37500 === 0) this.target = Math.max(MIN_TARGET, this.target - 0.01); // alle 100 s vorsichtig zurück
    }
    return true;
  }
}
registerProcessor("winstream-player", Player);
