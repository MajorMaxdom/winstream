// Package web contains the browser frontend, embedded into the server binary.
package web

import "embed"

//go:embed index.html manifest.webmanifest icon-192.png icon-512.png style.css boot.js app.js input.js clipboard.js cursor.js manage.js quality.js dock.js audio.js audio-worklet.js mic.js mic-worklet.js login.html login.js start.html start.js
var Files embed.FS
