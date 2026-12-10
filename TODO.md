# To-do

## 2026-12-11

Needed before 1.0.0:

- [ ] **Sound and lips:** play a video with speech in the browser. Do the lips match the sound, does anything crackle or stall? (Measured: sound about 80 ms behind the picture.)
- [ ] **Monitors without power:** briefly unplug both Lenovos while the host stays on. Do the audio outputs disappear, and does the sound come back after plugging them in, without a restart? What to check: [docs/measurements.md](docs/measurements.md), section "Test plan".
- [ ] **Microphone:** speak into a Windows program ("CABLE Output"). Is it clear, without dropouts or echo? (So far only checked that sound arrives.)
- [ ] **Restart Windows with the button** in the manage panel. Does everything come back by itself? (Only the restart of winstream is tested.)
- [ ] **App:** trust the certificate on the MacBook and install winstream in Chrome.
- [ ] **GitHub:** decide whether to delete and recreate the repository, so that the old commits are gone for good.

## Later

- [ ] Bandwidth test in a real browser with a throttled network (on another computer)
- [ ] Host and monitors without power at the same time (only if it is convenient anyway)

## Done

- [x] "Bring the desktop back" with a real RDP connection (2026-12-10)
