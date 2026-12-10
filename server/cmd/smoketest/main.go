// smoketest verbindet sich wie ein Browser mit winstream und prüft das Abnahmekriterium von Etappe 1:
// Verbindungsaufbau (bis zum ersten Keyframe) unter 2 s und mindestens 30 fps stabil.
package main

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"sort"
	"time"

	"github.com/coder/websocket"
)

func main() {
	url := flag.String("url", "wss://localhost:8443/ws", "WebSocket-URL")
	dur := flag.Duration("d", 30*time.Second, "Messdauer")
	minFPS := flag.Float64("min-fps", 30, "Mindest-fps (jede Sekunde)")
	maxConnect := flag.Duration("max-connect", 2*time.Second, "maximale Zeit bis zum ersten Keyframe")
	inputTest := flag.Bool("input", false, "Eingabetest: Maus und Tastatur senden und lokal prüfen (bewegt den Mauszeiger!)")
	// Standard an: Ohne Änderungen am Bild entstehen keine Frames (dup_frames: false), die fps-Messung wäre sinnlos.
	flag.BoolVar(&wiggle, "wiggle", true, "während der Messung die Maus per WebSocket im Kreis bewegen (125 Hz)")
	clipTest := flag.Bool("clip", false, "Zwischenablage prüfen (überschreibt sie!)")
	adapter := flag.Int("adapter", -1, "DXGI-Adapter des gestreamten Monitors (für -input), -1 = NVIDIA automatisch")
	screen := flag.Int("screen", 0, "Bildschirm (0 = Hauptbildschirm)")
	flag.IntVar(&sizeW, "w", 1600, "gemeldete Fensterbreite (virtuelle Monitore)")
	flag.IntVar(&sizeH, "h", 900, "gemeldete Fensterhöhe (virtuelle Monitore)")
	flag.Float64Var(&sizeDPR, "dpr", 1, "gemeldete Pixeldichte (devicePixelRatio)")
	flag.StringVar(&resizeTo, "resize", "", "nach der halben Messdauer diese Größe melden, z. B. 1080x1920")
	flag.IntVar(&sizeZoom, "zoom", 100, "gewählte Skalierung in Prozent")
	flag.StringVar(&authFile, "auth", `C:\src\winstream\data\auth.json`, "Passwortdatei des Servers (für die lokale Anmeldung)")
	flag.Parse()
	*url = fmt.Sprintf("%s?screen=%d", *url, *screen)
	if *clipTest {
		if err := runClip(*url); err != nil {
			fmt.Fprintln(os.Stderr, "FEHLER:", err)
			os.Exit(1)
		}
		return
	}
	if *inputTest {
		if err := runInput(*url, *adapter); err != nil {
			fmt.Fprintln(os.Stderr, "FEHLER:", err)
			os.Exit(1)
		}
		return
	}
	if err := run(*url, *dur, *minFPS, *maxConnect); err != nil {
		fmt.Fprintln(os.Stderr, "FEHLER:", err)
		os.Exit(1)
	}
}

func run(url string, dur time.Duration, minFPS float64, maxConnect time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), dur+10*time.Second)
	defer cancel()
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}

	start := time.Now()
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
	if wiggle {
		go wiggleMouse(ctx, conn)
	}
	if resizeTo != "" {
		var w, h int
		if _, err := fmt.Sscanf(resizeTo, "%dx%d", &w, &h); err != nil {
			return fmt.Errorf("-resize: %w", err)
		}
		go func() {
			time.Sleep(dur / 2)
			b, _ := json.Marshal(map[string]any{"type": "size", "w": w, "h": h, "dpr": sizeDPR, "zoom": sizeZoom})
			_ = conn.Write(ctx, websocket.MessageText, b)
			fmt.Printf("Größe gemeldet   %dx%d\n", w, h)
		}()
	}

	var (
		gaps      []float64 // ms zwischen aufeinanderfolgenden Frames
		sizes     []int
		keySizes  []int
		lastAt    time.Time
		codec     string
		firstKey  time.Duration
		measStart time.Time
		perSec    = map[int]int{}
		bytes     int64
		frames    int
		keys      int
		seqGaps   int
		lastSeq   uint32
		transitUs []int64
	)
	for {
		typ, b, err := conn.Read(ctx)
		if err != nil {
			return fmt.Errorf("lesen: %w", err)
		}
		now := time.Now()
		if typ == websocket.MessageText {
			var m struct {
				Type, Codec, Mode, Name, Text string
				W, H                          int
				Scale                         int
			}
			if json.Unmarshal(b, &m) == nil {
				switch m.Type {
				case "config":
					codec = m.Codec
				case "screen":
					fmt.Printf("Bildschirm       %s %s %dx%d, Skalierung %d %%\n", m.Mode, m.Name, m.W, m.H, m.Scale)
				case "error":
					return fmt.Errorf("Server: %s", m.Text)
				}
			}
			continue
		}
		if len(b) < 14 || b[0] != 1 {
			continue
		}
		key := b[1]&1 != 0
		seq := binary.BigEndian.Uint32(b[10:14])
		if firstKey == 0 {
			if !key {
				return fmt.Errorf("erster Frame ist kein Keyframe")
			}
			firstKey = now.Sub(start)
			measStart = now
		} else if seq != lastSeq+1 {
			seqGaps++
		}
		lastSeq = seq
		el := now.Sub(measStart)
		if el >= dur {
			break
		}
		perSec[int(el/time.Second)]++
		frames++
		bytes += int64(len(b))
		if key {
			keys++
			keySizes = append(keySizes, len(b))
		} else {
			sizes = append(sizes, len(b))
		}
		if !lastAt.IsZero() {
			gaps = append(gaps, float64(now.Sub(lastAt).Microseconds())/1000)
		}
		lastAt = now
		// Server und Test laufen auf demselben Rechner: gleiche Uhr.
		transitUs = append(transitUs, now.UnixMicro()-int64(binary.BigEndian.Uint64(b[2:10])))
	}

	secs := int(dur / time.Second)
	minSec := frames
	for s := 0; s < secs; s++ {
		if perSec[s] < minSec {
			minSec = perSec[s]
		}
	}
	sort.Slice(transitUs, func(i, j int) bool { return transitUs[i] < transitUs[j] })
	pct := func(p float64) float64 { return float64(transitUs[int(p*float64(len(transitUs)-1))]) / 1000 }

	fmt.Printf("Codec            %s\n", codec)
	fmt.Printf("Aufbau           %d ms (bis erster Keyframe)\n", firstKey.Milliseconds())
	fmt.Printf("Frames           %d in %s, %.1f fps im Mittel, min %d fps/s\n", frames, dur, float64(frames)/dur.Seconds(), minSec)
	fmt.Printf("Bitrate          %.1f Mbit/s\n", float64(bytes*8)/dur.Seconds()/1e6)
	fmt.Printf("Keyframes        %d, Lücken in Sequenz %d\n", keys, seqGaps)
	fmt.Printf("Server->Client   p50 %.2f ms, p95 %.2f ms, max %.2f ms\n", pct(0.5), pct(0.95), pct(1))
	sort.Float64s(gaps)
	g := func(p float64) float64 { return gaps[int(p*float64(len(gaps)-1))] }
	over := func(ms float64) int {
		n := 0
		for _, v := range gaps {
			if v > ms {
				n++
			}
		}
		return n
	}
	fmt.Printf("Frame-Abstand    p50 %.1f ms, p99 %.1f ms, max %.1f ms; >25 ms: %d, >40 ms: %d\n",
		g(0.5), g(0.99), g(1), over(25), over(40))
	sort.Ints(sizes)
	if len(sizes) > 0 {
		fmt.Printf("Delta-Frames     p50 %d KB, p99 %d KB, max %d KB\n",
			sizes[len(sizes)/2]/1024, sizes[len(sizes)*99/100]/1024, sizes[len(sizes)-1]/1024)
	}
	if len(keySizes) > 0 {
		fmt.Printf("Keyframes        %v KB\n", kb(keySizes))
	}

	var fails []string
	if firstKey > maxConnect {
		fails = append(fails, fmt.Sprintf("Aufbau %v > %v", firstKey.Round(time.Millisecond), maxConnect))
	}
	if float64(minSec) < minFPS {
		fails = append(fails, fmt.Sprintf("min %d fps/s < %.0f", minSec, minFPS))
	}
	if len(fails) > 0 {
		return fmt.Errorf("Abnahme nicht erfüllt: %v", fails)
	}
	fmt.Println("OK: Abnahmekriterien Etappe 1 (Aufbau, fps) erfüllt")
	return nil
}

var (
	sizeW, sizeH int
	sizeDPR      float64
	resizeTo     string
)

// sendSize meldet den Bildschirm an (wie der Browser direkt nach dem Verbinden).
func sendSize(ctx context.Context, conn *websocket.Conn) error {
	b, _ := json.Marshal(map[string]any{"type": "size", "w": sizeW, "h": sizeH, "dpr": sizeDPR, "zoom": sizeZoom})
	return conn.Write(ctx, websocket.MessageText, b)
}
