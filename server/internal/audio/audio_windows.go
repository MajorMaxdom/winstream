package audio

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

const (
	// PacketMs is the length of an Opus packet.
	PacketMs = 10
	// After this much uninterrupted silence nothing is sent any more.
	silenceHold = 500 * time.Millisecond
	retryEvery  = 2 * time.Second
)

// Streamer captures as long as somebody is listening.
type Streamer struct {
	Log    *slog.Logger
	FFmpeg string

	mu     sync.Mutex
	subs   map[int]func([]byte)
	next   int
	cancel context.CancelFunc
	done   chan struct{}
}

// Subscribe delivers every Opus packet (48 kHz, stereo, 10 ms) to f. f must not block.
func (s *Streamer) Subscribe(f func([]byte)) (unsubscribe func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.subs == nil {
		s.subs = map[int]func([]byte){}
	}
	id := s.next
	s.next++
	s.subs[id] = f
	if len(s.subs) == 1 {
		ctx, cancel := context.WithCancel(context.Background())
		prev, done := s.done, make(chan struct{})
		s.cancel, s.done = cancel, done
		go func() {
			defer close(done)
			if prev != nil {
				<-prev
			}
			s.run(ctx)
		}()
	}
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, ok := s.subs[id]; !ok {
			return
		}
		delete(s.subs, id)
		if len(s.subs) == 0 {
			s.cancel()
		}
	}
}

func (s *Streamer) emit(p []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range s.subs {
		f(p)
	}
}

// run keeps capture and encoder alive. If there is no device, it waits quietly until there is one.
func (s *Streamer) run(ctx context.Context) {
	var last string
	for ctx.Err() == nil {
		err := s.session(ctx)
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			last = ""
			continue // device changed
		}
		if err.Error() != last {
			s.Log.Warn("sound", "err", err)
			last = err.Error()
		}
		select {
		case <-ctx.Done():
		case <-time.After(retryEvery):
		}
	}
}

func (s *Streamer) session(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	enc, err := startEncoder(ctx, s.FFmpeg, s.emit)
	if err != nil {
		return err
	}
	defer enc.close()
	var gate silenceGate
	return capture(ctx, func(id string) { s.Log.Info("capturing sound", "device", id) }, func(pcm []byte) error {
		if gate.skip(pcm) {
			return nil
		}
		_, err := enc.in.Write(pcm)
		if err != nil {
			return fmt.Errorf("Opus-Encoder: %w", err)
		}
		return nil
	})
}

// silenceGate holds back silence as soon as it has lasted for silenceHold.
type silenceGate struct{ quiet time.Duration }

func (g *silenceGate) skip(pcm []byte) bool {
	if len(bytes.TrimLeft(pcm, "\x00")) > 0 {
		g.quiet = 0
		return false
	}
	g.quiet += time.Duration(len(pcm)/frameBytes) * time.Second / Rate
	return g.quiet > silenceHold
}

type encoder struct {
	in   io.WriteCloser
	cmd  *exec.Cmd
	done chan struct{}
}

func startEncoder(ctx context.Context, ffmpeg string, onPacket func([]byte)) (*encoder, error) {
	cmd := exec.CommandContext(ctx, ffmpeg, "-hide_banner", "-nostats", "-loglevel", "error",
		"-probesize", "32", "-analyzeduration", "0", "-fflags", "nobuffer",
		// WAV instead of raw data: the s16le reader cannot be kept from collecting blocks of 40 ms (141 instead of 20 ms).
		"-f", "wav", "-max_size", fmt.Sprint(Rate/1000*PacketMs*frameBytes), "-i", "pipe:0",
		"-c:a", "libopus", "-application", "lowdelay", "-frame_duration", fmt.Sprint(PacketMs), "-b:a", "128k",
		"-f", "ogg", "-page_duration", fmt.Sprint(PacketMs*1000), "-flush_packets", "1", "pipe:1")
	cmd.WaitDelay = 2 * time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start ffmpeg: %w", err)
	}
	e := &encoder{in: in, cmd: cmd, done: make(chan struct{})}
	if _, err := in.Write(WAVHeader()); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, fmt.Errorf("ffmpeg: %w", err)
	}
	go func() {
		defer close(e.done)
		r := newOggReader(out)
		for i := 0; ; i++ {
			p, err := r.next()
			if err != nil {
				if !errors.Is(err, io.EOF) {
					_ = cmd.Process.Kill()
				}
				return
			}
			if i >= 2 { // OpusHead and OpusTags
				onPacket(p)
			}
		}
	}()
	return e, nil
}

// CapturePCM delivers the sound Windows plays (48 kHz, stereo, 16 bit) until ctx ends, across device changes.
// Nothing is delivered while nothing plays.
func CapturePCM(ctx context.Context, f func([]byte)) {
	for ctx.Err() == nil {
		err := capture(ctx, func(string) {}, func(p []byte) error { f(p); return nil })
		if err != nil {
			select {
			case <-ctx.Done():
			case <-time.After(retryEvery):
			}
		}
	}
}

// Duration is the playing time of n bytes of PCM.
func Duration(n int) time.Duration { return time.Duration(n/frameBytes) * time.Second / Rate }

// Bytes is the size of PCM with playing time d.
func Bytes(d time.Duration) int { return int(d*Rate/time.Second) * frameBytes }

// WAVHeader describes an endless WAV stream.
func WAVHeader() []byte {
	h := []byte("RIFF\xff\xff\xff\xffWAVEfmt ")
	h = binary.LittleEndian.AppendUint32(h, 16)
	h = binary.LittleEndian.AppendUint16(h, 1) // PCM
	h = binary.LittleEndian.AppendUint16(h, Channels)
	h = binary.LittleEndian.AppendUint32(h, Rate)
	h = binary.LittleEndian.AppendUint32(h, Rate*frameBytes)
	h = binary.LittleEndian.AppendUint16(h, frameBytes)
	h = binary.LittleEndian.AppendUint16(h, 16)
	return append(h, "data\xff\xff\xff\xff"...)
}

func (e *encoder) close() {
	_ = e.in.Close()
	_ = e.cmd.Process.Kill()
	<-e.done
	_ = e.cmd.Wait()
}
