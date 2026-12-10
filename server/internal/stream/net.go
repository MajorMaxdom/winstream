package stream

import "time"

// netStep is a quality step for slow connections.
type netStep struct {
	Percent int  // share of the bitrate
	Sub     bool // colour only in half resolution (4:2:0)
	Small   bool // shrink the picture to two thirds
	FPS     int  // > 0: highest frame rate
}

// Full colour goes first: with videos NVENC does not keep the bitrate with it (46 instead of 20 Mbit/s, docs/measurements.md).
var netSteps = []netStep{{Percent: 100}, {Percent: 50, Sub: true}, {Percent: 25, Sub: true}, {Percent: 12, Sub: true, Small: true, FPS: 20}}

const (
	netRepeat   = 20 * time.Second // two backlogs within this time: the network cannot carry the amount of data
	netWait     = 15 * time.Second // without a backlog for this long before trying to raise the quality
	netWaitMax  = 10 * time.Minute
	netSettled  = 5 * time.Minute // held for this long: the waiting time starts from the beginning
	netQuietMax = 125_000         // bytes per second: the picture is practically still
)

// netControl picks the step. Every change costs an encoder restart (~350 ms of still picture). So it is only lowered when
// the backlog forces a restart anyway, and raised preferably while the picture is still and nobody notices the restart.
type netControl struct {
	step   int
	last   time.Time     // last congestion
	raised time.Time     // last raise
	wait   time.Duration // doubles when raising leads straight to the next backlog
	start  time.Time     // start of the current measuring window (1 s)
	bytes  int
	quiet  bool
}

// congested reports a backlog (send buffer full). Returns true if the step was lowered.
func (n *netControl) congested(now time.Time) bool {
	repeated := now.Sub(n.last) < netRepeat
	tooEarly := now.Sub(n.raised) < netWait
	n.last = now
	if n.step == len(netSteps)-1 || (!repeated && !tooEarly) {
		return false
	}
	switch {
	case tooEarly:
		n.wait = min(max(n.wait, netWait)*2, netWaitMax)
		n.raised = time.Time{}
	case now.Sub(n.raised) > netSettled:
		n.wait = netWait
	}
	n.step++
	return true
}

// sent counts the amount of data. Returns true if the step was raised.
func (n *netControl) sent(now time.Time, size int) bool {
	n.bytes += size
	if now.Sub(n.start) < time.Second {
		return false
	}
	n.quiet = n.bytes < netQuietMax
	n.start, n.bytes = now, 0
	calm := min(now.Sub(n.last), now.Sub(n.raised))
	if n.step == 0 || calm < n.wait || (!n.quiet && calm < 2*n.wait) {
		return false
	}
	n.step--
	n.raised = now
	return true
}
