package main

import (
	"fmt"
	"net/http"
	"os"

	"winstream/server/internal/auth"
)

var authFile string

// authHeader meldet den Test über die lokale Passwortdatei an (leer, wenn kein Passwort gesetzt ist).
func authHeader() http.Header {
	h := http.Header{}
	tok, err := auth.LocalToken(authFile)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Anmeldung:", err)
	}
	if tok != "" {
		h.Set("Cookie", auth.CookieName+"="+tok)
	}
	return h
}
