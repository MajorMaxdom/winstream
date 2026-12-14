// Judges once per second how well the connection works and what is to blame: the network or this browser.
// One bad second is normal (the encoder restarts, a window opens), so two of the last five have to agree.

const KEEP = 5;
const grade = (v, fair, poor) => (v === null ? 0 : v > poor ? 2 : v > fair ? 1 : 0);

// s: rtt and maxGap (longest gap between pictures) in ms, percent = share of the bitrate,
// decode = average time from arrival to the finished picture in ms, queue = pictures waiting for the decoder,
// busy = the server reported that this browser does not read the pictures fast enough (on a fast network): the gaps
// are then its own fault, not the network's.
export function setupQuality() {
  let last = [];
  return {
    reset() { last = []; },
    add(s) {
      const net = Math.max(grade(s.rtt, 40, 150), s.busy ? 0 : grade(s.maxGap, 100, 300), grade(100 - s.percent, 0, 50));
      const own = s.busy ? 2 : Math.max(grade(s.decode, 40, 100), grade(s.queue, 5, 15));
      last.push({ net, own });
      if (last.length > KEEP) last.shift();
      const second = (k) => last.map((x) => x[k]).sort((a, b) => b - a)[1] || 0;
      const n = second("net"), o = second("own");
      const level = Math.max(n, o);
      return {
        level: ["good", "fair", "poor"][level],
        cause: !level ? "" : n === o ? "both" : n > o ? "network" : "browser",
      };
    },
  };
}

export const CAUSE = {
  "": "The connection is good",
  network: "The network is slowing things down",
  browser: "This browser cannot decode the pictures fast enough",
  both: "Network and browser are both struggling",
};
