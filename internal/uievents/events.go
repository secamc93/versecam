// Package uievents: pedidos para la app (abrir un archivo en el explorador,
// una URL en el navegador BR) que llegan desde fuera del proceso del panel,
// por ejemplo del MCP de versecam que corre dentro de un agente. Se guardan
// en un archivo por workspace; el panel los consulta por GET.
package uievents

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type Event struct {
	At     int64  `json:"at"` // unix ms
	Kind   string `json:"kind"`
	Worker string `json:"worker"`
	Path   string `json:"path,omitempty"`
	URL    string `json:"url,omitempty"`
	Note   string `json:"note,omitempty"`
}

var mu sync.Mutex

func file(ws string) string {
	dir, err := os.UserCacheDir()
	if err != nil {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "versecam", "ui", ws+".jsonl")
}

// Push agrega un pedido. Conserva solo los ultimos.
func Push(ws string, ev Event) error {
	mu.Lock()
	defer mu.Unlock()
	ev.At = time.Now().UnixMilli()
	path := file(ws)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	events := read(path)
	events = append(events, ev)
	if len(events) > 30 {
		events = events[len(events)-30:]
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".ev-*")
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	for _, e := range events {
		_ = enc.Encode(e)
	}
	f.Close()
	return os.Rename(f.Name(), path)
}

// Since devuelve los pedidos posteriores a since (unix ms).
func Since(ws string, since int64) []Event {
	mu.Lock()
	defer mu.Unlock()
	out := []Event{}
	for _, e := range read(file(ws)) {
		if e.At > since {
			out = append(out, e)
		}
	}
	return out
}

func read(path string) []Event {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []Event
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e Event
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			out = append(out, e)
		}
	}
	return out
}
