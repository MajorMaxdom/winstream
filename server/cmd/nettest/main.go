// nettest receives a screen over an artificially throttled connection and shows every second the frame rate, amount of
// data, age of the pictures and the quality chosen by the server. A lot has to move on the screen for this.
package main

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"winstream/server/internal/auth"
)

// slowConn reads at most rate bit/s (0 = not throttled).
type slowConn struct {
	net.Conn
	rate *atomic.Int64
	next time.Time
}

func (c *slowConn) Read(b []byte) (int, error) {
	r := c.rate.Load()
	if r > 0 && len(b) > 8<<10 {
		b = b[:8<<10]
	}
	n, err := c.Conn.Read(b)
	if r > 0 {
		if now := time.Now(); c.next.Before(now) {
			c.next = now
		}
		c.next = c.next.Add(time.Duration(int64(n) * 8 * int64(time.Second) / r))
		time.Sleep(time.Until(c.next))
	}
	return n, err
}

func main() {
	url := flag.String("url", "wss://localhost:8443/ws", "WebSocket URL")
	screen := flag.Int("screen", 1, "screen")
	plan := flag.String("plan", "0:5,8:15,0:50", "sections Mbit/s:seconds, 0 = not throttled")
	authFile := flag.String("auth", `C:\src\winstream\data\auth.json`, "password file of the server")
	flag.Parse()
	if err := run(*url, *screen, *plan, *authFile); err != nil {
		fmt.Fprintln(os.Stderr, "FAILED:", err)
		os.Exit(1)
	}
}

func run(url string, screen int, plan, authFile string) error {
	tok, err := auth.LocalToken(authFile)
	if err != nil {
		return err
	}
	var rate atomic.Int64
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // localhost only
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			_ = c.(*net.TCPConn).SetReadBuffer(64 << 10) // otherwise the receiver buffers for seconds
			return &slowConn{Conn: c, rate: &rate}, nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	conn, _, err := websocket.Dial(ctx, fmt.Sprintf("%s?screen=%d", url, screen), &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: tr}, HTTPHeader: http.Header{"Cookie": {auth.CookieName + "=" + tok}}})
	if err != nil {
		return err
	}
	defer conn.CloseNow()
	conn.SetReadLimit(16 << 20)
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"type":"size","w":1920,"h":1080,"dpr":1,"zoom":100,"full":true}`)); err != nil {
		return err
	}

	type sample struct {
		age  float64
		size int
	}
	samples := make(chan sample, 10000)
	var percent atomic.Int64
	go func() {
		defer cancel()
		for {
			typ, b, err := conn.Read(ctx)
			if err != nil {
				return
			}
			if typ == websocket.MessageText {
				var m struct {
					Type    string
					Percent int64
				}
				if json.Unmarshal(b, &m) == nil && m.Type == "net" {
					percent.Store(m.Percent)
				}
				continue
			}
			if len(b) >= 14 {
				samples <- sample{float64(time.Now().UnixMicro()-int64(binary.BigEndian.Uint64(b[2:10]))) / 1000, len(b)}
			}
		}
	}()
	fmt.Println("  s   line      quality    fps   Mbit/s   age p50    max")
	sec := 0
	for _, part := range strings.Split(plan, ",") {
		r, d, _ := strings.Cut(part, ":")
		mbit, err1 := strconv.Atoi(r)
		secs, err2 := strconv.Atoi(d)
		if err1 != nil || err2 != nil {
			return fmt.Errorf("-plan: %q", part)
		}
		rate.Store(int64(mbit) * 1e6)
		for range secs {
			select {
			case <-time.After(time.Second):
			case <-ctx.Done():
				return fmt.Errorf("connection closed")
			}
			sec++
			var ages []float64
			bytes := 0
			for len(samples) > 0 {
				s := <-samples
				ages = append(ages, s.age)
				bytes += s.size
			}
			line := "frei"
			if mbit > 0 {
				line = fmt.Sprintf("%d Mbit", mbit)
			}
			if len(ages) == 0 {
				fmt.Printf("%3d  %8s   %5d %%     0\n", sec, line, percent.Load())
				continue
			}
			slices.Sort(ages)
			fmt.Printf("%3d  %8s   %5d %%   %3d   %6.1f   %6.0f ms %5.0f ms\n", sec, line, percent.Load(), len(ages),
				float64(bytes)*8/1e6, ages[len(ages)/2], ages[len(ages)-1])
		}
	}
	return nil
}
