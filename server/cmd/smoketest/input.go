package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"syscall"
	"time"
	"unsafe"

	"github.com/coder/websocket"

	"winstream/server/internal/display"
)

var (
	user32               = syscall.NewLazyDLL("user32.dll")
	procGetCursorPos     = user32.NewProc("GetCursorPos")
	procGetAsyncKeyState = user32.NewProc("GetAsyncKeyState")
)

func cursorPos() (int32, int32) {
	var p struct{ X, Y int32 }
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	return p.X, p.Y
}

func keyDown(vk uintptr) bool {
	r, _, _ := procGetAsyncKeyState.Call(vk)
	return r&0x8000 != 0
}

// runInput checks the input path end to end: WebSocket -> server -> SendInput -> Windows.
func runInput(url string, adapter int) error {
	display.SetDPIAware()
	adapter, err := display.ResolveAdapter(adapter)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	conn, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPClient: client, HTTPHeader: authHeader()})
	if err != nil {
		return err
	}
	defer conn.CloseNow()
	conn.SetReadLimit(16 << 20)
	if err := checkFree(ctx, conn); err != nil {
		return err
	}
	if err := sendSize(ctx, conn); err != nil {
		return err
	}
	// The server tells which monitor is streamed ("screen"); its position applies for the check.
	var rect display.Rect
	for rect.W() == 0 {
		typ, b, err := conn.Read(ctx)
		if err != nil {
			return fmt.Errorf("wait for the screen: %w", err)
		}
		var m struct{ Type, Name, Text string }
		if typ != websocket.MessageText || json.Unmarshal(b, &m) != nil {
			continue
		}
		if m.Type == "error" {
			return fmt.Errorf("Server: %s", m.Text)
		}
		if m.Type == "screen" {
			o, err := display.FindOutput(adapter, m.Name)
			if err != nil {
				return err
			}
			rect = o.Rect
			fmt.Printf("screen %s at %d,%d (%dx%d)\n", m.Name, rect.Left, rect.Top, rect.W(), rect.H())
		}
	}
	go func() { // drain the video data
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				return
			}
		}
	}()
	send := func(m map[string]any) error {
		b, _ := json.Marshal(m)
		return conn.Write(ctx, websocket.MessageText, b)
	}
	origX, origY := cursorPos()
	fails := 0
	check := func(name string, okv bool, detail string) {
		state := "OK    "
		if !okv {
			state = "FAILED"
			fails++
		}
		fmt.Printf("%s %-28s %s\n", state, name, detail)
	}

	for _, p := range [][2]float64{{0, 0}, {0.5, 0.5}, {1, 1}, {0.25, 0.75}} {
		if err := send(map[string]any{"type": "mabs", "x": p[0], "y": p[1]}); err != nil {
			return err
		}
		time.Sleep(100 * time.Millisecond)
		wx := rect.Left + int32(p[0]*float64(rect.W()-1)+0.5)
		wy := rect.Top + int32(p[1]*float64(rect.H()-1)+0.5)
		x, y := cursorPos()
		dx, dy := x-wx, y-wy
		check(fmt.Sprintf("mouse absolute (%.2f, %.2f)", p[0], p[1]), dx >= -1 && dx <= 1 && dy >= -1 && dy <= 1,
			fmt.Sprintf("want %d,%d is %d,%d", wx, wy, x, y))
	}

	x0, y0 := cursorPos()
	send(map[string]any{"type": "mrel", "dx": -40, "dy": -30})
	time.Sleep(100 * time.Millisecond)
	x1, y1 := cursorPos()
	check("mouse relative 1:1 (-40, -30)", x1 == x0-40 && y1 == y0-30, fmt.Sprintf("%d,%d -> %d,%d", x0, y0, x1, y1))

	const vkLShift, vkRMenu = 0xA0, 0xA5
	send(map[string]any{"type": "key", "code": "ShiftLeft", "down": true})
	time.Sleep(100 * time.Millisecond)
	check("key ShiftLeft pressed", keyDown(vkLShift), "")
	send(map[string]any{"type": "key", "code": "ShiftLeft", "down": false})
	time.Sleep(100 * time.Millisecond)
	check("key ShiftLeft released", !keyDown(vkLShift), "")

	send(map[string]any{"type": "key", "code": "AltRight", "down": true})
	time.Sleep(100 * time.Millisecond)
	check("AltGr (extended) pressed", keyDown(vkRMenu), "")
	send(map[string]any{"type": "reset"})
	time.Sleep(100 * time.Millisecond)
	check("reset releases AltGr", !keyDown(vkRMenu), "")

	// Mouse pointer back to where it was.
	user32.NewProc("SetCursorPos").Call(uintptr(origX), uintptr(origY))

	if fails > 0 {
		return fmt.Errorf("%d input test(s) failed", fails)
	}
	fmt.Println("OK: the input path works")
	return nil
}
