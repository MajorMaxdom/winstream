# To-do

## Check on 2026-12-11

- [ ] **Sound and lips:** play a video with speech in the browser. Do the lips match the sound, does anything crackle or stall? (Measured: sound about 80 ms behind the picture.)
- [ ] **Monitors without power:** briefly unplug both Lenovos while the host stays on. Do the audio outputs disappear, and does the sound come back after plugging them in, without a restart? What to check: [docs/measurements.md](docs/measurements.md), section "Test plan".

Once these two are done, stage 6 is finished.

- [ ] **"Bring the desktop back":** connect with RDP, open winstream in the browser, press the button. (Tested only with a simulated server.)
- [ ] **App:** trust the certificate on the MacBook and install winstream in Chrome.

## Later

- [ ] Bandwidth test in a real browser with a throttled network (on another computer)
- [ ] Host and monitors without power at the same time (only if it is convenient anyway)
