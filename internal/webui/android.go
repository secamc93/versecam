package webui

// API del panel Android: el emulador del worker (internal/android) pintado
// por cuadros JPEG, con la misma forma que la del navegador (todo por GET:
// el webview de la app de escritorio pierde los cuerpos de POST).

import (
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"versecam/internal/android"
	"versecam/internal/config"
)

// androidIdle: sin panel ni agente que lo use en este tiempo, el emulador se
// apaga solo (no quedan emuladores huerfanos si la app se cierra con el
// panel abierto: se recogen al volver a abrirla).
const androidIdle = 15 * time.Minute

var reaperOnce sync.Once

func registerAndroid(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/android/{id}/state", handleAndroidState)
	mux.HandleFunc("GET /api/android/{id}/frame", handleAndroidFrame)
	mux.HandleFunc("GET /api/android/{id}/input", handleAndroidInput)
	mux.HandleFunc("GET /api/android/{id}/stop", handleAndroidStop)
	mux.HandleFunc("GET /api/android/{id}/alive", handleAndroidAlive)
	mux.HandleFunc("GET /api/android/avds", handleAndroidAVDs)
	reaperOnce.Do(func() {
		go func() {
			for {
				android.Reap(androidIdle)
				time.Sleep(time.Minute)
			}
		}()
	})
}

// handleAndroidState arranca el emulador si hace falta (sin esperar) y
// devuelve su estado. ?w=&h= es el tamaño del panel en px reales.
func handleAndroidState(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := resolveWorker(id); err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	v, err := android.Get(config.ActiveWSName, id, config.AndroidAVD)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	width, _ := strconv.Atoi(r.URL.Query().Get("w"))
	height, _ := strconv.Atoi(r.URL.Query().Get("h"))
	writeJSON(w, http.StatusOK, v.Sync(width, height))
}

func androidViewer(w http.ResponseWriter, r *http.Request) (*android.Viewer, bool) {
	id := r.PathValue("id")
	if _, err := resolveWorker(id); err != nil {
		writeError(w, http.StatusNotFound, err)
		return nil, false
	}
	v := android.Lookup(config.ActiveWSName, id)
	if v == nil {
		writeError(w, http.StatusConflict, errors.New("el panel Android no esta abierto"))
		return nil, false
	}
	return v, true
}

// handleAndroidFrame: ultimo cuadro JPEG; 204 si no hay uno mas nuevo que ?seq=.
func handleAndroidFrame(w http.ResponseWriter, r *http.Request) {
	v, ok := androidViewer(w, r)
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

func handleAndroidInput(w http.ResponseWriter, r *http.Request) {
	v, ok := androidViewer(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	kind := q.Get("t")
	if kind == "" {
		writeError(w, http.StatusBadRequest, errors.New("falta t"))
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

func handleAndroidStop(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := resolveWorker(id); err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	var err error
	if v := android.Lookup(config.ActiveWSName, id); v != nil {
		err = v.Stop()
	} else {
		err = android.Stop(config.ActiveWSName, id)
	}
	if err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"ok": "emulador apagado"})
}

func handleAndroidAVDs(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"avds": android.AVDs(), "configured": config.AndroidAVD})
}

// handleAndroidAlive dice si el worktree ya tiene su emulador corriendo, sin
// arrancarlo (state si lo arranca): el panel lo usa para mostrarse solo en los
// worktrees que ya tienen uno.
func handleAndroidAlive(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := resolveWorker(id); err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	inst, ok := android.Load(config.ActiveWSName, id)
	writeJSON(w, http.StatusOK, map[string]bool{"alive": ok && inst.Alive()})
}
