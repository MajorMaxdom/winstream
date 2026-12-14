package screens

import (
	"context"
	"log/slog"
	"os"
	"syscall"
	"testing"
	"time"

	"winstream/server/internal/apps"
	"winstream/server/internal/config"
	"winstream/server/internal/display"
)

// TestLiveApp streams Notepad as a program slot: own monitor, region without the taskbar, resize, release. It only
// touches the window of the Notepad it starts and skips when a Notepad is open already.
//
//	WINSTREAM_APPS=1 go test -run TestLiveApp -v ./server/internal/screens
func TestLiveApp(t *testing.T) {
	if os.Getenv("WINSTREAM_APPS") == "" {
		t.Skip("set WINSTREAM_APPS=1: opens Notepad and a virtual monitor")
	}
	if len(apps.Running("notepad.exe")) > 0 {
		t.Skip("a Notepad is open: the test would take it over")
	}
	display.SetDPIAware()
	cfg := config.Default()
	cfg.Screens.Mode = "physical" // do not touch the screens, only the program monitor
	cfg.Screens.Idle = 0
	cfg.Apps = []config.App{{Name: "Notepad", Path: "notepad.exe"}}
	m := New(slog.New(slog.NewTextHandler(os.Stderr, nil)), cfg)
	defer m.Stop()

	t0 := time.Now()
	idx, _, info, changed, err := m.AttachApp(context.Background(), AppRef{Config: 0}, 1280, 720, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	var hwnd uintptr
	var pid uint32
	m.mu.Lock()
	if st := m.slots[idx].app; st != nil {
		hwnd, pid = st.hwnd, st.pid
	}
	m.mu.Unlock()
	defer func() {
		postClose(hwnd)
		if p, err := os.FindProcess(int(pid)); err == nil {
			time.Sleep(500 * time.Millisecond)
			p.Kill()
		}
	}()
	t.Logf("attached in %v: slot %d, info %+v", time.Since(t0).Round(time.Millisecond), idx, info)
	if idx != cfg.Screens.Max || info.Type != "app" || info.App == "" {
		t.Fatalf("slot %d, info %+v", idx, info)
	}
	if abs(int(info.W)-1280) > 2 || abs(int(info.H)-720) > 40 {
		t.Errorf("picture %dx%d, wanted about 1280x720", info.W, info.H)
	}
	r, err := m.Rect(idx)
	if err != nil {
		t.Fatal(err)
	}
	if r.W() != info.W || r.H() != info.H {
		t.Errorf("Rect %+v does not match the picture %dx%d", r, info.W, info.H)
	}
	if !apps.Inside(apps.Rect(hwnd), r) || apps.Rect(hwnd).W()-r.W() > 32 {
		t.Errorf("window %+v not filling the region %+v", apps.Rect(hwnd), r)
	}
	if rs := m.programRects(); len(rs) != 1 {
		t.Errorf("programRects %v", rs)
	}

	// a second viewer gets the same slot
	idx2, _, _, ch2, err := m.AttachApp(context.Background(), AppRef{Config: 0}, 1280, 720, 1, 0)
	if err != nil || idx2 != idx {
		t.Fatalf("second attach: slot %d, %v", idx2, err)
	}
	m.Detach(idx2, ch2)

	info, ok, err := m.Resize(idx, 1000, 700, 1, 0)
	if err != nil || !ok {
		t.Fatalf("resize: %v %v", ok, err)
	}
	r, _ = m.Rect(idx)
	t.Logf("resized: info %dx%d, rect %+v, window %+v", info.W, info.H, r, apps.Rect(hwnd))
	if abs(int(info.W)-1000) > 2 || abs(int(info.H)-700) > 40 || !apps.Inside(apps.Rect(hwnd), r) || apps.Rect(hwnd).W()-r.W() > 32 {
		t.Errorf("after resize: picture %dx%d, window %+v, region %+v", info.W, info.H, apps.Rect(hwnd), r)
	}

	m.Detach(idx, changed)
	for t1 := time.Now(); time.Since(t1) < 5*time.Second; time.Sleep(100 * time.Millisecond) {
		m.mu.Lock()
		done := m.slots[idx].app == nil && m.slots[idx].virt == nil
		m.mu.Unlock()
		if done {
			break
		}
	}
	prim := apps.PrimaryRect()
	if !apps.Inside(apps.Rect(hwnd), prim) {
		t.Errorf("after the stream the window %+v is not on the primary monitor %+v", apps.Rect(hwnd), prim)
	}
	if !apps.Alive(hwnd) {
		t.Error("the program has to keep running")
	}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func postClose(h uintptr) {
	if h != 0 {
		syscall.NewLazyDLL("user32.dll").NewProc("PostMessageW").Call(h, 0x0010, 0, 0) // WM_CLOSE
	}
}
