// Package web enthält das Browser-Frontend, eingebettet in die Server-Binary.
package web

import "embed"

//go:embed index.html style.css app.js input.js clipboard.js cursor.js manage.js audio.js audio-worklet.js mic.js mic-worklet.js login.html login.js
var Files embed.FS
