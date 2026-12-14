// apptest is the feasibility check for docs/appstream.md for streaming single programs: it creates a virtual monitor, starts a program,
// moves its window there maximized, captures only that monitor, and checks where a dialog of the program opens.
//
//	go run ./server/cmd/apptest [-exe notepad.exe] [-out dir]
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"

	"winstream/server/internal/apps"
	"winstream/server/internal/display"
	"winstream/server/internal/vdisplay"
)

var (
	user32                  = syscall.NewLazyDLL("user32.dll")
	procEnumWindows         = user32.NewProc("EnumWindows")
	procGetWindowThreadPID  = user32.NewProc("GetWindowThreadProcessId")
	procIsWindowVisible     = user32.NewProc("IsWindowVisible")
	procGetWindowRect       = user32.NewProc("GetWindowRect")
	procSetWindowPos        = user32.NewProc("SetWindowPos")
	procShowWindow          = user32.NewProc("ShowWindow")
	procSetForegroundWindow = user32.NewProc("SetForegroundWindow")
	procGetForegroundWindow = user32.NewProc("GetForegroundWindow")
	procGetWindowText       = user32.NewProc("GetWindowTextW")
	procPostMessage         = user32.NewProc("PostMessageW")
	procGetWindow           = user32.NewProc("GetWindow")
	procGetClassName        = user32.NewProc("GetClassNameW")
	procAllowSetForeground  = user32.NewProc("AllowSetForegroundWindow")
)

func main() {
	exe := flag.String("exe", "notepad.exe", "program to start")
	out := flag.String("out", ".", "folder for the pictures")
	flag.Parse()
	display.SetDPIAware()
	adapter, err := display.ResolveAdapter(-1)
	must(err)
	dev, err := vdisplay.Open()
	must(err)
	defer dev.Close()
	lo, hi, err := display.AdapterLUID(adapter)
	must(err)
	must(dev.SetRenderAdapter(lo, hi))
	stopPing := make(chan struct{})
	go func() {
		for {
			select {
			case <-stopPing:
				return
			case <-time.After(time.Second):
				dev.Ping()
			}
		}
	}()
	defer close(stopPing)

	t0 := time.Now()
	mon, err := dev.Add(1600, 900, 60, "winstream app", "WSAPP1")
	must(err)
	defer func() {
		dev.Remove(mon)
		fmt.Println("virtual monitor removed")
	}()
	var name string
	var o display.Output
	for time.Since(t0) < 5*time.Second {
		if name == "" {
			name, _ = display.TargetSourceName(mon.LUIDLow, mon.LUIDHigh, mon.TargetID)
		}
		if name != "" {
			if o, err = display.FindOutput(adapter, name); err == nil {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if o.Rect.W() == 0 {
		fmt.Println("monitor did not appear")
		return
	}
	fmt.Printf("monitor %s output %d rect %+v after %v\n", name, o.Index, o.Rect, time.Since(t0).Round(time.Millisecond))

	before := allWindows()
	cmd := exec.Command(*exe)
	must(cmd.Start())
	pid := uint32(cmd.Process.Pid)
	fmt.Println("started", *exe, "pid", pid)
	var hwnd uintptr
	for i := 0; i < 30 && hwnd == 0; i++ {
		time.Sleep(100 * time.Millisecond)
		hwnd = findWindow(pid)
	}
	for i := 0; i < 100 && hwnd == 0; i++ { // the window belongs to another process (Explorer, Edge, Store apps)
		for h := range allWindows() {
			if !before[h] {
				hwnd = h
				break
			}
		}
		if hwnd == 0 {
			time.Sleep(100 * time.Millisecond)
		}
	}
	if hwnd == 0 {
		fmt.Println("no new window")
		return
	}
	procGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&pid))) // from now on: the process that owns the window
	fmt.Printf("window %#x %q class %q rect %+v\n", hwnd, text(hwnd), class(hwnd), rect(hwnd))

	r := o.Rect
	procShowWindow.Call(hwnd, 1)                                                                   // SW_SHOWNORMAL: a maximized window would not change the monitor
	procSetWindowPos.Call(hwnd, 0, uintptr(r.Left+50), uintptr(r.Top+50), 800, 600, 0x0004|0x0010) // NOZORDER|NOACTIVATE
	procShowWindow.Call(hwnd, 3)                                                                   // SW_MAXIMIZE
	time.Sleep(700 * time.Millisecond)
	fmt.Printf("after moving: rect %+v (monitor %+v)\n", rect(hwnd), r)
	grab(o.Index, filepath.Join(*out, "app1.png"))
	work := apps.WorkArea(r)
	region := fmt.Sprintf(":video_size=%dx%d:offset_x=%d:offset_y=%d", work.W()&^1, work.H()&^1, work.Left-r.Left, work.Top-r.Top)
	grabWith(o.Index, region, filepath.Join(*out, "app1-work.png"))

	// A dialog: WM_COMMAND with "Open" would depend on the program; use the system menu "About" for Notepad,
	// else Ctrl+O as keys.
	// Windows only lets the process with the last input take the foreground: a short Alt press first.
	keys(0x12, 0)
	procSetForegroundWindow.Call(hwnd)
	time.Sleep(300 * time.Millisecond)
	if fg, _, _ := procGetForegroundWindow.Call(); fg != hwnd {
		fmt.Printf("could not bring the program to the front (foreground is %q) - no keys sent\n", text(fg))
		procPostMessage.Call(hwnd, 0x0010, 0, 0)
		time.Sleep(time.Second)
		cmd.Process.Kill()
		return
	}
	fmt.Println("program is in front")
	keys(0x11, 'O') // Ctrl+O
	time.Sleep(1500 * time.Millisecond)
	fg, _, _ := procGetForegroundWindow.Call()
	fmt.Printf("foreground after Ctrl+O: %#x %q class %q rect %+v\n", fg, text(fg), class(fg), rect(fg))
	grab(o.Index, filepath.Join(*out, "app2.png"))
	var fgPID uint32
	procGetWindowThreadPID.Call(fg, uintptr(unsafe.Pointer(&fgPID)))
	if fg != hwnd && fgPID == pid { // only windows of the started program
		procPostMessage.Call(fg, 0x0010, 0, 0) // WM_CLOSE the dialog
		time.Sleep(500 * time.Millisecond)
	}
	procPostMessage.Call(hwnd, 0x0010, 0, 0)
	time.Sleep(1 * time.Second)
	cmd.Process.Kill()
}

type rc struct{ L, T, R, B int32 }

func rect(h uintptr) rc {
	var r rc
	procGetWindowRect.Call(h, uintptr(unsafe.Pointer(&r)))
	return r
}

func text(h uintptr) string {
	var b [256]uint16
	procGetWindowText.Call(h, uintptr(unsafe.Pointer(&b[0])), 256)
	return syscall.UTF16ToString(b[:])
}

func class(h uintptr) string {
	var b [256]uint16
	procGetClassName.Call(h, uintptr(unsafe.Pointer(&b[0])), 256)
	return syscall.UTF16ToString(b[:])
}

var found uintptr
var wantPID uint32
var cb = syscall.NewCallback(func(h, _ uintptr) uintptr {
	var p uint32
	procGetWindowThreadPID.Call(h, uintptr(unsafe.Pointer(&p)))
	if v, _, _ := procIsWindowVisible.Call(h); p == wantPID && v != 0 {
		if o, _, _ := procGetWindow.Call(h, 4); o == 0 { // GW_OWNER: top-level main window
			found = h
			return 0
		}
	}
	return 1
})

func findWindow(pid uint32) uintptr {
	found, wantPID = 0, pid
	procEnumWindows.Call(cb, 0)
	return found
}

var procKeybd = user32.NewProc("keybd_event")

func keys(mod, k byte) {
	procKeybd.Call(uintptr(mod), 0, 0, 0)
	if k != 0 {
		procKeybd.Call(uintptr(k), 0, 0, 0)
		procKeybd.Call(uintptr(k), 0, 2, 0)
	}
	procKeybd.Call(uintptr(mod), 0, 2, 0)
}

func grab(idx int, path string) { grabWith(idx, "", path) }

func grabWith(idx int, extra, path string) {
	c := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-y", "-init_hw_device", "d3d11va", "-filter_complex",
		fmt.Sprintf("ddagrab=output_idx=%d:framerate=10%s,hwdownload,format=bgra", idx, extra), "-frames:v", "10", "-update", "1", path)
	if b, err := c.CombinedOutput(); err != nil {
		fmt.Println("grab:", err, string(b))
		return
	}
	fmt.Println("picture", path)
}

func must(err error) {
	if err != nil {
		fmt.Println("error:", err)
		os.Exit(1)
	}
}

var all map[uintptr]bool
var allCB = syscall.NewCallback(func(h, _ uintptr) uintptr {
	if v, _, _ := procIsWindowVisible.Call(h); v != 0 {
		if o, _, _ := procGetWindow.Call(h, 4); o == 0 && text(h) != "" {
			all[h] = true
		}
	}
	return 1
})

// allWindows lists the visible unowned top-level windows with a title.
func allWindows() map[uintptr]bool {
	all = map[uintptr]bool{}
	procEnumWindows.Call(allCB, 0)
	return all
}
