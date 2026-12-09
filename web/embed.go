// Package web enthält das Browser-Frontend, eingebettet in die Server-Binary.
package web

import "embed"

//go:embed index.html style.css app.js input.js
var Files embed.FS
