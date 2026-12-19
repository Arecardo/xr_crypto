package web

import (
	"encoding/json"
	"mime"
	"net/http"

	"github.com/Arecardo/xr_crypto/internal/rules"
)

// sameOriginJSON guards the endpoints that write. Another site can send a form
// here; it cannot fake Origin, and it cannot send JSON without a preflight that
// we never approve.
func sameOriginJSON(r *http.Request) bool {
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return r.Header.Get("Origin") == "http://"+r.Host && kind == "application/json"
}

// handleRules serves a writing endpoint that only writes the local rules file.
func handleRules(mux *http.ServeMux, store *rules.Store) {
	reply := func(w http.ResponseWriter) {
		v, err := store.View()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("GET /rules", func(w http.ResponseWriter, r *http.Request) { reply(w) })
	mux.HandleFunc("POST /rules", func(w http.ResponseWriter, r *http.Request) {
		if !sameOriginJSON(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var in rules.Settings
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
			http.Error(w, "请求无法解析", http.StatusBadRequest)
			return
		}
		if err := store.Save(in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		reply(w)
	})
}
