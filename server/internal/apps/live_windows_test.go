package apps

import (
	"context"
	"os"
	"testing"
	"time"
	"unsafe"

	"winstream/server/internal/display"
	"winstream/server/internal/vdisplay"
)

// TestLive starts Notepad on its own virtual monitor. It only touches windows of the started program.
//
//	WINSTREAM_APPS=1 go test -run TestLive -v ./server/internal/apps
func TestLive(t *testing.T) {
	if os.Getenv("WINSTREAM_APPS") == "" {
		t.Skip("set WINSTREAM_APPS=1: opens Notepad and a virtual monitor")
	}
	display.SetDPIAware()
	mon := virtualMonitor(t)
	primary := display.Rect{Right: 1920, Bottom: 1080}
	if a, err := display.ResolveAdapter(-1); err == nil {
		if r, err := display.OutputRect(a, 0); err == nil {
			primary = r
		}
	}

	w, err := Launch(context.Background(), "notepad.exe", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("window %#x %q pid %d exe %s", w.HWND, w.Title, w.PID, w.Exe)
	defer func() {
		procPostMessage.Call(w.HWND, 0x0010, 0, 0) // WM_CLOSE: Notepad without changes just closes
		if p, err := os.FindProcess(int(w.PID)); err == nil {
			time.Sleep(500 * time.Millisecond)
			p.Kill()
		}
	}()
	found := false
	for _, x := range Windows() {
		found = found || x.HWND == w.HWND
	}
	if !found {
		t.Error("Windows() does not list the new window")
	}

	t0 := time.Now()
	if err := Place(w.HWND, mon); err != nil {
		t.Fatal(err)
	}
	work := WorkArea(mon)
	t.Logf("placed in %v: window %+v, monitor %+v, work area %+v", time.Since(t0).Round(time.Millisecond), rect(w.HWND), mon, work)
	if !zoomed(w.HWND) || !inside(rect(w.HWND), mon) {
		t.Fatal("not maximized on the monitor")
	}
	if work.W() != mon.W() || work.H() >= mon.H() {
		t.Logf("note: work area %dx%d of %dx%d", work.W(), work.H(), mon.W(), mon.H())
	}

	if err := Front(w.HWND); err != nil {
		t.Fatal(err)
	}
	keys(0x11, 'O') // Ctrl+O: the Open dialog
	var dlg uintptr
	for i := 0; i < 30 && dlg == 0; i++ {
		time.Sleep(100 * time.Millisecond)
		if fg, _, _ := procGetForeground.Call(); fg != w.HWND && pidOf(fg) == w.PID {
			if v, _, _ := procIsWindowVisible.Call(fg); v != 0 { // shown a moment after it gets the focus
				dlg = fg
			}
		}
	}
	if dlg == 0 {
		t.Fatal("no dialog")
	}
	t.Logf("dialog %q at %+v", title(dlg), rect(dlg))
	if !inside(rect(dlg), mon) {
		t.Error("the dialog opened outside the program's monitor")
	}
	// Push it away and let Strays bring it back.
	procSetWindowPos.Call(dlg, 0, uintptr(primary.Left+100), uintptr(primary.Top+100), 0, 0, 0x0001|swpNoZOrder|swpNoActive) // SWP_NOSIZE
	if inside(rect(dlg), mon) {
		t.Fatal("could not move the dialog away")
	}
	if n := Strays(w.PID, mon); n < 1 || !inside(rect(dlg), mon) {
		t.Errorf("Strays moved %d, dialog at %+v", n, rect(dlg))
	}
	procPostMessage.Call(dlg, 0x0010, 0, 0)
	time.Sleep(300 * time.Millisecond)

	Release(w.HWND, primary)
	if zoomed(w.HWND) || !inside(rect(w.HWND), primary) {
		t.Errorf("after Release: %+v, primary %+v", rect(w.HWND), primary)
	}
}

var (
	procIsWindowVisible = user32.NewProc("IsWindowVisible")
	procPostMessage     = user32.NewProc("PostMessageW")
	procKeybd           = user32.NewProc("keybd_event")
)

func pidOf(h uintptr) uint32 {
	var p uint32
	procGetWindowThreadPID.Call(h, uintptr(unsafe.Pointer(&p)))
	return p
}

func keys(mod, k byte) {
	procKeybd.Call(uintptr(mod), 0, 0, 0)
	procKeybd.Call(uintptr(k), 0, 0, 0)
	procKeybd.Call(uintptr(k), 0, 2, 0)
	procKeybd.Call(uintptr(mod), 0, 2, 0)
}

func virtualMonitor(t *testing.T) display.Rect {
	adapter, err := display.ResolveAdapter(-1)
	if err != nil {
		t.Fatal(err)
	}
	dev, err := vdisplay.Open()
	if err != nil {
		t.Skip("no SudoVDA:", err)
	}
	lo, hi, err := display.AdapterLUID(adapter)
	if err == nil {
		err = dev.SetRenderAdapter(lo, hi)
	}
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for ctx.Err() == nil {
			dev.Ping()
			time.Sleep(time.Second)
		}
	}()
	m, err := dev.Add(1600, 900, 60, "winstream apptest", "WSAPPT")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		dev.Remove(m)
		cancel()
		dev.Close()
	})
	for t0 := time.Now(); time.Since(t0) < 5*time.Second; time.Sleep(50 * time.Millisecond) {
		if name, err := display.TargetSourceName(m.LUIDLow, m.LUIDHigh, m.TargetID); err == nil && name != "" {
			if o, err := display.FindOutput(adapter, name); err == nil {
				return o.Rect
			}
		}
	}
	t.Fatal("virtual monitor does not appear")
	return display.Rect{}
}
