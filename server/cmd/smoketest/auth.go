package main

import (
	"fmt"
	"net/http"
	"os"

	"winstream/server/internal/auth"
)

var authFile string

// authHeader signs the test in with the local password file (empty if no password is set).
func authHeader() http.Header {
	h := http.Header{}
	tok, err := auth.LocalToken(authFile)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sign-in:", err)
	}
	if tok != "" {
		h.Set("Cookie", auth.CookieName+"="+tok)
	}
	return h
}
