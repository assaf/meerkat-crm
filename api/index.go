package handler

import (
	"net/http"
	"strings"
	"sync"

	"meerkat/server"
)

var (
	once      sync.Once
	app       *server.App
	setupErr  error
)

// Handler is the Vercel Go function entrypoint. Rewrite rules in vercel.json
// forward /api/* and /carddav/* here with the original path in the ?p=
// query parameter, which is restored before handing off to the Gin router.
func Handler(w http.ResponseWriter, r *http.Request) {
	once.Do(func() {
		app, setupErr = server.Setup()
	})
	if setupErr != nil {
		http.Error(w, "server setup failed", http.StatusInternalServerError)
		return
	}
	if p := r.URL.Query().Get("p"); p != "" && strings.HasPrefix(p, "/") {
		r.URL.Path = p
	}
	app.Router.ServeHTTP(w, r)
}
