// Package web enthält das Browser-Frontend, eingebettet in die Server-Binary.
package web

import "embed"

//go:embed index.html style.css app.js
var Files embed.FS
