// apitest checks the management functions against a running server: view-only links and their limits, recording,
// disconnecting and (with -restart) restarting. It uses screen 2, so the picture of screen 1 is only briefly affected.
package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"winstream/server/internal/auth"
	"winstream/server/internal/desk"
	"winstream/server/internal/input"
)

var (
	base   = flag.String("url", "https://localhost:8443", "server")
	client = &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}, // localhost only
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	failed bool
)

func check(name string, ok bool, info ...any) {
	s := "ok    "
	if !ok {
		s, failed = "FAILED", true
	}
	fmt.Println(s, name, fmt.Sprint(info...))
}

func call(cookie, method, path string, body any) (int, []byte, *http.Response) {
	b, _ := json.Marshal(body)
	r, _ := http.NewRequest(method, *base+path, bytes.NewReader(b))
	r.Header.Set("Cookie", cookie)
	res, err := client.Do(r)
	if err != nil {
		return 0, []byte(err.Error()), nil
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	return res.StatusCode, out, res
}

type conn struct {
	ws     *websocket.Conn
	frames atomic.Int64
	hello  chan map[string]any
	closed chan websocket.StatusCode
}

func dial(cookie string) *conn {
	ctx := context.Background()
	ws, _, err := websocket.Dial(ctx, strings.Replace(*base, "http", "ws", 1)+"/ws?screen=1", &websocket.DialOptions{HTTPClient: client, HTTPHeader: http.Header{"Cookie": {cookie}}})
	if err != nil {
		fmt.Println("FAILED connect:", err)
		os.Exit(1)
	}
	ws.SetReadLimit(64 << 20)
	c := &conn{ws: ws, hello: make(chan map[string]any, 1), closed: make(chan websocket.StatusCode, 1)}
	go func() {
		for {
			typ, b, err := ws.Read(ctx)
			if err != nil {
				c.closed <- websocket.CloseStatus(err)
				return
			}
			var m map[string]any
			if typ == websocket.MessageBinary {
				if b[0] == 1 {
					c.frames.Add(1)
				}
			} else if json.Unmarshal(b, &m) == nil && m["type"] == "hello" {
				c.hello <- m
			}
		}
	}()
	c.send(map[string]any{"type": "size", "w": 1280, "h": 720, "dpr": 1, "cursor": true})
	return c
}

func (c *conn) send(v any) {
	b, _ := json.Marshal(v)
	_ = c.ws.Write(context.Background(), websocket.MessageText, b)
}

func (c *conn) ended() websocket.StatusCode {
	select {
	case s := <-c.closed:
		return s
	case <-time.After(8 * time.Second):
		return 0
	}
}

func main() {
	restart := flag.Bool("restart", false, "also restart winstream")
	leave := flag.Bool("leave", false, "also lock and unlock the desktop (disconnects everybody)")
	authFile := flag.String("auth", `C:\src\winstream\data\auth.json`, "password file of the server")
	flag.Parse()
	tok, err := auth.LocalToken(*authFile)
	if err != nil || tok == "" {
		fmt.Println("needs the password file", err)
		os.Exit(1)
	}
	full := auth.CookieName + "=" + tok

	code, b, _ := call(full, "POST", "/api/shares", map[string]int{"screen": 1, "minutes": 5})
	var sh struct {
		Path  string     `json:"path"`
		Share auth.Share `json:"share"`
	}
	_ = json.Unmarshal(b, &sh)
	check("create link", code == 200 && strings.HasPrefix(sh.Path, "view?t="))
	code, _, res := call("", "GET", "/"+sh.Path, nil)
	check("open link", code == 303 && len(res.Cookies()) == 1)
	guest := res.Cookies()[0].Name + "=" + res.Cookies()[0].Value

	g := dial(guest)
	check("guest without host is turned away", g.ended() == 4002)

	h := dial(full)
	time.Sleep(3 * time.Second)
	check("host gets frames", h.frames.Load() > 30, h.frames.Load())
	g = dial(guest)
	check("guest is marked as guest", (<-g.hello)["guest"] == true)
	time.Sleep(3 * time.Second)
	check("guest gets frames", g.frames.Load() > 30, g.frames.Load())

	x0, y0 := input.Windows{}.CursorPos()
	g.send(map[string]any{"type": "mabs", "x": 0.31, "y": 0.77})
	time.Sleep(300 * time.Millisecond)
	x1, y1 := input.Windows{}.CursorPos()
	check("guest cannot move the mouse", x0 == x1 && y0 == y1, " (fails if somebody moves it right now)")
	for _, p := range []string{"/api/status", "/files?seq=1", "/clip"} {
		code, _, _ := call(guest, "GET", p, nil)
		check("guest has no access to "+p, code == 401, " ", code)
	}
	_, hb, _ := call(guest, "GET", "/healthz", nil)
	check("guest sees no details", !bytes.Contains(hb, []byte("clients")))

	code, b, _ = call(full, "POST", "/api/recording", map[string]any{"on": true, "screen": 1, "sound": true})
	check("start recording", code == 200, " ", strings.TrimSpace(string(b)))
	time.Sleep(8 * time.Second)
	t := time.Now()
	code, _, _ = call(full, "POST", "/api/recording", map[string]any{"on": false})
	check("stop recording", code == 200 && time.Since(t) < 3*time.Second, " took ", time.Since(t).Round(time.Millisecond))
	_, b, _ = call(full, "GET", "/api/status", nil)
	var st struct {
		Recordings []struct{ Name string }
		Clients    []struct {
			ID, Browser string
			Screen      int
			Guest       bool
		}
	}
	_ = json.Unmarshal(b, &st)
	check("recording is listed", len(st.Recordings) > 0)
	if len(st.Recordings) > 0 {
		name := "/api/recordings/" + st.Recordings[0].Name
		_, mp4, _ := call(full, "GET", name, nil)
		f := os.TempDir() + `\winstream-apitest.mp4`
		_ = os.WriteFile(f, mp4, 0o644)
		out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_name,width,height,duration,avg_frame_rate:format=duration", "-of", "csv=p=0", f).CombinedOutput()
		s := strings.Join(strings.Fields(string(out)), " | ")
		check("recording has picture and sound", err == nil && strings.Contains(s, "h264") && strings.Contains(s, "aac"), " ", s)
		_ = os.Remove(f)
		code, _, _ = call(full, "DELETE", name, nil)
		check("delete recording", code == 204, " ", code)
	}
	for _, p := range []string{"..%2f..%2fconfig.yaml", "auth.json"} {
		code, _, _ := call(full, "GET", "/api/recordings/"+p, nil)
		check("no other files: "+p, code == 404, " ", code)
	}

	code, _, _ = call(full, "DELETE", "/api/shares/"+sh.Share.ID, nil)
	check("revoke link ends the guest", code == 204 && g.ended() == 4002)
	code, _, _ = call("", "GET", "/"+sh.Path, nil)
	check("revoked link is gone", code == 410, " ", code)

	for _, c := range st.Clients {
		if !c.Guest && c.Screen == 2 && c.Browser == "unknown" { // this program, not a real browser
			call(full, "POST", "/api/clients/"+c.ID+"/disconnect", nil)
		}
	}
	check("disconnect host", h.ended() == 4002)

	h = dial(full)
	code, _, res = call(full, "POST", "/api/signout", map[string]bool{"all": false})
	check("sign out ends the connection and removes the cookie", code == 204 && h.ended() == 4002 && len(res.Cookies()) == 1 && res.Cookies()[0].MaxAge < 0, " ", code)

	lost := 0
	for range 15 {
		h = dial(full)
		time.Sleep(700 * time.Millisecond)
		call(full, "POST", "/api/signout", map[string]bool{"all": false})
		if h.ended() != 4002 {
			lost++
		}
	}
	check("the reason always arrives", lost == 0, " lost ", lost, " of 15")

	if *leave {
		h = dial(full)
		time.Sleep(3 * time.Second)
		code, _, _ = call(full, "POST", "/api/leave", nil)
		check("lock desktop ends all connections", code == 202 && h.ended() == 4002, " ", code)
		for i := 0; i < 50 && !desk.Abandoned(); i++ {
			time.Sleep(100 * time.Millisecond)
		}
		check("the monitors show the sign-in", desk.Abandoned() && !desk.Attached())
		time.Sleep(5 * time.Second)
		check("stays locked", desk.Abandoned())
		t := time.Now()
		h = dial(full)
		for time.Since(t) < 20*time.Second && h.frames.Load() == 0 {
			time.Sleep(20 * time.Millisecond)
		}
		check("connecting unlocks it", h.frames.Load() > 0 && desk.InputDesktop() == "Default", " first picture after ", time.Since(t).Round(10*time.Millisecond))
		if err := desk.TakeBack(); err != nil { // nothing to do if the check above was fine
			fmt.Println(err)
		}
		_ = h.ws.CloseNow()
	}

	if *restart {

		code, _, _ = call(full, "POST", "/api/restart", map[string]string{"target": "winstream"})
		t := time.Now()
		err := errors.New("not back")
		time.Sleep(700 * time.Millisecond)
		for time.Since(t) < 20*time.Second && err != nil {
			time.Sleep(200 * time.Millisecond)
			if c, b, _ := call(full, "GET", "/healthz", nil); c == 200 && bytes.Contains(b, []byte(`"uptime"`)) {
				err = nil
			}
		}
		check("restart winstream", code == 202 && err == nil, " back after ", time.Since(t).Round(100*time.Millisecond))
	}
	if failed {
		os.Exit(1)
	}
	fmt.Println("ALL OK")
}
