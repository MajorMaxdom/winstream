// uactest checks the helper for the secure desktop end to end: it opens a UAC dialog (from a process without
// administrator rights), checks that winstream still delivers pictures, and closes the dialog with Esc through
// winstream. The dialog appears on the monitors of the server; nothing is confirmed.
//
//	go run ./server/cmd/uactest [-url https://localhost:8443] [-auth data\auth.json]
package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/coder/websocket"

	"winstream/server/internal/auth"
	"winstream/server/internal/desk"
)

var (
	advapi32         = syscall.NewLazyDLL("advapi32.dll")
	procRestricted   = advapi32.NewProc("CreateRestrictedToken")
	procSetTokenInfo = advapi32.NewProc("SetTokenInformation")
	procCreateAsUser = advapi32.NewProc("CreateProcessAsUserW")
)

func main() {
	base := flag.String("url", "https://localhost:8443", "server")
	authFile := flag.String("auth", `data\auth.json`, "password file of the server")
	openOnly := flag.Bool("open", false, "only open a UAC dialog and leave it for a person to answer")
	flag.Parse()
	if *openOnly {
		if err := uacDialog(); err != nil {
			fail("could not open the dialog", err)
		}
		fmt.Println("UAC dialog opened, answer it in the browser")
		return
	}
	tok, err := auth.LocalToken(*authFile)
	if err != nil || tok == "" {
		fail("needs the password file", err)
	}
	if desk.InputDesktop() != "Default" {
		fail("the normal desktop must be active at the start, it is", desk.InputDesktop())
	}

	ctx := context.Background()
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	ws, _, err := websocket.Dial(ctx, strings.Replace(*base, "http", "ws", 1)+"/ws", &websocket.DialOptions{HTTPClient: client,
		HTTPHeader: http.Header{"Cookie": {auth.CookieName + "=" + tok}}})
	if err != nil {
		fail("connect:", err)
	}
	defer ws.Close(websocket.StatusNormalClosure, "")
	ws.SetReadLimit(64 << 20)
	var frames atomic.Int64
	go func() {
		for {
			typ, b, err := ws.Read(ctx)
			if err != nil {
				return
			}
			if typ == websocket.MessageBinary && len(b) > 0 && b[0] == 1 {
				frames.Add(1)
			}
		}
	}()
	send := func(v any) {
		b, _ := json.Marshal(v)
		_ = ws.Write(ctx, websocket.MessageText, b)
	}
	send(map[string]any{"type": "size", "w": 1280, "h": 720, "dpr": 1, "cursor": true})
	time.Sleep(3 * time.Second)
	check("pictures before", frames.Load() > 20, frames.Load())

	if err := uacDialog(); err != nil {
		fail("open a UAC dialog:", err)
	}
	t := time.Now()
	for desk.InputDesktop() != "" && time.Since(t) < 10*time.Second {
		time.Sleep(50 * time.Millisecond)
	}
	check("UAC dialog is open", desk.InputDesktop() == "", time.Since(t).Round(10*time.Millisecond))
	defer func() { _ = exec.Command("taskkill", "/f", "/im", "consent.exe").Run() }()
	time.Sleep(2 * time.Second) // the encoder restarts on the secure desktop
	n := frames.Load()
	time.Sleep(3 * time.Second)
	check("pictures of the UAC dialog", frames.Load()-n > 20, frames.Load()-n, "in 3 s")

	send(map[string]any{"type": "key", "code": "Escape", "down": true})
	send(map[string]any{"type": "key", "code": "Escape", "down": false})
	t = time.Now()
	for desk.InputDesktop() != "Default" && time.Since(t) < 5*time.Second {
		time.Sleep(50 * time.Millisecond)
	}
	ok := desk.InputDesktop() == "Default"
	check("Esc through winstream closes it", ok, time.Since(t).Round(10*time.Millisecond))
	if !ok {
		_ = exec.Command("taskkill", "/f", "/im", "consent.exe").Run() // do not leave the dialog open
		fmt.Println("dialog closed with taskkill")
		os.Exit(1)
	}
	time.Sleep(3 * time.Second)
	n = frames.Load()
	time.Sleep(2 * time.Second)
	check("pictures of the normal desktop again", frames.Load()-n > 15, frames.Load()-n, "in 2 s")
	if failed {
		os.Exit(1)
	}
	fmt.Println("ALL OK")
}

var failed bool

func check(name string, ok bool, info ...any) {
	s := "ok    "
	if !ok {
		s, failed = "FAILED", true
	}
	fmt.Println(append([]any{s, name}, info...)...)
}

func fail(a ...any) {
	fmt.Println(append([]any{"FAILED"}, a...)...)
	os.Exit(1)
}

// uacDialog starts PowerShell without administrator rights (medium integrity), which asks for elevation of cmd.exe.
// The built-in administrator would otherwise not see a dialog at all.
func uacDialog() error {
	p, _ := syscall.GetCurrentProcess()
	var t syscall.Token
	if err := syscall.OpenProcessToken(p, syscall.TOKEN_ALL_ACCESS, &t); err != nil {
		return err
	}
	defer t.Close()
	var r syscall.Handle
	if ok, _, err := procRestricted.Call(uintptr(t), 0x1|0x4, 0, 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(&r))); ok == 0 { // DISABLE_MAX_PRIVILEGE | LUA_TOKEN
		return fmt.Errorf("CreateRestrictedToken: %w", err)
	}
	defer syscall.CloseHandle(r)
	sid := []byte{1, 1, 0, 0, 0, 0, 0, 16, 0, 0x20, 0, 0} // S-1-16-8192, medium
	label := struct {
		sid  uintptr
		attr uint32
	}{uintptr(unsafe.Pointer(&sid[0])), 0x20}
	if ok, _, err := procSetTokenInfo.Call(uintptr(r), 25, uintptr(unsafe.Pointer(&label)), unsafe.Sizeof(label)+uintptr(len(sid))); ok == 0 {
		return fmt.Errorf("integrity level: %w", err)
	}
	cmd, _ := syscall.UTF16PtrFromString(`powershell.exe -NoProfile -WindowStyle Hidden -Command Start-Process cmd.exe -Verb RunAs -ArgumentList '/c','exit'`)
	var si syscall.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi syscall.ProcessInformation
	if ok, _, err := procCreateAsUser.Call(uintptr(r), 0, uintptr(unsafe.Pointer(cmd)), 0, 0, 0, 0x08000000, 0, 0,
		uintptr(unsafe.Pointer(&si)), uintptr(unsafe.Pointer(&pi))); ok == 0 {
		return fmt.Errorf("CreateProcessAsUser: %w", err)
	}
	syscall.CloseHandle(pi.Thread)
	syscall.CloseHandle(pi.Process)
	return nil
}
