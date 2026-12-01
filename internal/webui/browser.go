package webui

// API de la vista BR: el navegador Chromium del worker (internal/browser)
// pintado por screencast. Todo por GET con query: el webview de la app de
// escritorio pierde los cuerpos de POST.

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"versecam/internal/browser"
	"versecam/internal/config"
	"versecam/internal/uievents"
)

func registerBrowser(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/browser/{id}/state", handleBrowserState)
	mux.HandleFunc("GET /api/browser/{id}/frame", handleBrowserFrame)
	mux.HandleFunc("GET /api/browser/{id}/input", handleBrowserInput)
	mux.HandleFunc("GET /api/browser/{id}/stop", handleBrowserStop)
	mux.HandleFunc("GET /api/ui/events", handleUIEvents)
}

// handleUIEvents: pedidos del MCP de versecam para la app (show_file,
// show_url). ?since= en unix ms; la respuesta trae now para la siguiente.
func handleUIEvents(w http.ResponseWriter, r *http.Request) {
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	now := time.Now().UnixMilli()
	events := []uievents.Event{}
	if since > 0 {
		events = uievents.Since(config.ActiveWSName, since)
	}
	writeJSON(w, http.StatusOK, map[string]any{"now": now, "events": events})
}

func browserViewer(w http.ResponseWriter, r *http.Request) (*browser.Viewer, bool) {
	id := r.PathValue("id")
	if _, err := resolveWorker(id); err != nil {
		writeError(w, http.StatusNotFound, err)
		return nil, false
	}
	v, err := browser.Get(config.ActiveWSName, id)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err)
		return nil, false
	}
	return v, true
}

// handleBrowserState: pestañas, URL y numero del ultimo cuadro. ?w=&h= es el
// tamaño del panel: la pagina se emula a ese tamaño (clic 1:1).
func handleBrowserState(w http.ResponseWriter, r *http.Request) {
	v, ok := browserViewer(w, r)
	if !ok {
		return
	}
	width, _ := strconv.Atoi(r.URL.Query().Get("w"))
	height, _ := strconv.Atoi(r.URL.Query().Get("h"))
	zoom, _ := strconv.ParseFloat(r.URL.Query().Get("z"), 64)
	st, err := v.Sync(width, height, zoom)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// handleBrowserFrame devuelve el ultimo cuadro JPEG; 204 si no hay uno mas
// nuevo que ?seq=.
func handleBrowserFrame(w http.ResponseWriter, r *http.Request) {
	v, ok := browserViewer(w, r)
	if !ok {
		return
	}
	img, seq := v.Frame()
	since, _ := strconv.ParseInt(r.URL.Query().Get("seq"), 10, 64)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Seq", strconv.FormatInt(seq, 10))
	if len(img) == 0 || seq <= since {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	_, _ = w.Write(img)
}

func handleBrowserInput(w http.ResponseWriter, r *http.Request) {
	v, ok := browserViewer(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	kind := q.Get("t")
	if kind == "" {
		writeError(w, http.StatusBadRequest, errors.New("falta t"))
		return
	}
	if kind == "copy" || kind == "cut" || kind == "paste" {
		n, err := v.Clipboard(kind)
		if err != nil {
			writeError(w, http.StatusConflict, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": kind, "chars": n})
		return
	}
	args := map[string]string{}
	for key := range q {
		args[key] = q.Get(key)
	}
	if err := v.Input(kind, args); err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"ok": kind})
}

func handleBrowserStop(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := resolveWorker(id); err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	if err := browser.Stop(config.ActiveWSName, id); err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"ok": "navegador cerrado"})
}
