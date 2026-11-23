// Package browser: un Chromium por worktree, compartido entre la vista BR de
// versecam (que lo pinta por screencast y le reenvia clics y teclas) y el
// agente (que lo maneja con chrome-devtools-mcp por el mismo puerto CDP).
//
// El navegador es perezoso: no arranca con el agente, sino cuando se abre la
// vista BR o cuando la IA usa por primera vez una herramienta del navegador.
// El puerto es deterministico por workspace/worker para que el MCP del
// agente sepa a donde conectarse sin que el navegador exista todavia.
package browser

import (
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	portBase  = 9300
	portRange = 600
)

// Port es el puerto CDP del navegador del worker: fijo por ws/worker.
func Port(ws, worker string) int {
	h := fnv.New32a()
	h.Write([]byte(ws + "/" + worker))
	return portBase + int(h.Sum32()%portRange)
}

// Dir es el perfil del navegador del worker (cookies, sesiones, cache).
func Dir(ws, worker string) string {
	base, err := os.UserCacheDir()
	if err != nil {
		base = os.TempDir()
	}
	return filepath.Join(base, "versecam", "browser", safe(ws), safe(worker))
}

func safe(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == 0 {
			return '_'
		}
		return r
	}, s)
}

// Alive dice si hay un navegador CDP escuchando en el puerto.
func Alive(port int) bool {
	_, err := version(port)
	return err == nil
}

func version(port int) (map[string]any, error) {
	client := http.Client{Timeout: 700 * time.Millisecond}
	res, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/json/version", port))
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

func chromePath() (string, error) {
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"} {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}
	return "", errors.New("no se encontro Chrome/Chromium en el PATH")
}

// Ensure devuelve el puerto del navegador del worker, lanzandolo si hace
// falta. El proceso queda desacoplado (setsid): sobrevive a quien lo lanzo,
// sea el panel o el MCP del agente.
func Ensure(ws, worker string) (int, error) {
	port := Port(ws, worker)
	if Alive(port) {
		return port, nil
	}
	bin, err := chromePath()
	if err != nil {
		return 0, err
	}
	dir := Dir(ws, worker)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, err
	}
	logf, err := os.OpenFile(filepath.Join(dir, "chrome.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	defer logf.Close()
	cmd := exec.Command(bin,
		"--headless=new",
		"--remote-debugging-address=127.0.0.1",
		"--remote-debugging-port="+strconv.Itoa(port),
		"--user-data-dir="+dir,
		"--no-first-run", "--no-default-browser-check",
		"--disable-features=Translate,MediaRouter",
		"--window-size=1280,800",
		"about:blank",
	)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, logf, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	_ = os.WriteFile(filepath.Join(dir, "pid"), []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)
	_ = cmd.Process.Release()
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		if Alive(port) {
			return port, nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	return 0, fmt.Errorf("el navegador no respondio en :%d (ver %s)", port, filepath.Join(dir, "chrome.log"))
}

// Stop cierra el navegador del worker (Browser.close por CDP).
func Stop(ws, worker string) error {
	port := Port(ws, worker)
	info, err := version(port)
	if err != nil {
		return nil // ya estaba apagado
	}
	wsURL, _ := info["webSocketDebuggerUrl"].(string)
	if wsURL == "" {
		return errors.New("el navegador no expone webSocketDebuggerUrl")
	}
	conn, err := Dial(wsURL)
	if err != nil {
		return err
	}
	defer conn.Close()
	_, _ = conn.Call("Browser.close", nil, 2*time.Second)
	return nil
}

// Target es una pestaña del navegador.
type Target struct {
	ID    string `json:"id"`
	Type  string `json:"type"`
	Title string `json:"title"`
	URL   string `json:"url"`
	WS    string `json:"webSocketDebuggerUrl"`
}

// Pages lista las pestañas (solo type=page), en el orden de Chrome: la mas
// reciente primero.
func Pages(port int) ([]Target, error) {
	var all []Target
	if err := getJSON(port, "/json/list", &all); err != nil {
		return nil, err
	}
	var out []Target
	for _, t := range all {
		if t.Type == "page" && !strings.HasPrefix(t.URL, "devtools://") {
			out = append(out, t)
		}
	}
	return out, nil
}

func NewPage(port int, url string) (Target, error) {
	var t Target
	req, err := http.NewRequest(http.MethodPut, fmt.Sprintf("http://127.0.0.1:%d/json/new?%s", port, url), nil)
	if err != nil {
		return t, err
	}
	res, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		return t, err
	}
	defer res.Body.Close()
	return t, json.NewDecoder(res.Body).Decode(&t)
}

func ClosePage(port int, id string) error {
	var ignore any
	return getJSON(port, "/json/close/"+id, &ignore)
}

func getJSON(port int, path string, out any) error {
	res, err := (&http.Client{Timeout: 2 * time.Second}).Get(fmt.Sprintf("http://127.0.0.1:%d%s", port, path))
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return fmt.Errorf("%s: HTTP %d", path, res.StatusCode)
	}
	if strings.Contains(res.Header.Get("Content-Type"), "json") {
		return json.NewDecoder(res.Body).Decode(out)
	}
	return nil
}

// Navigate abre url en la pestaña principal del navegador del worker
// (lanzandolo si hace falta). Lo usa el MCP de versecam (show_url).
func Navigate(ws, worker, rawURL string) (string, error) {
	port, err := Ensure(ws, worker)
	if err != nil {
		return "", err
	}
	u := normalizeURL(rawURL)
	if u == "" {
		return "", fmt.Errorf("url vacia")
	}
	pages, err := Pages(port)
	if err != nil {
		return "", err
	}
	if len(pages) == 0 {
		if _, err := NewPage(port, u); err != nil {
			return "", err
		}
		return u, nil
	}
	conn, err := Dial(pages[0].WS)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	_, _ = conn.Call("Target.activateTarget", map[string]any{"targetId": pages[0].ID}, 3*time.Second)
	_, err = conn.Call("Page.navigate", map[string]any{"url": u}, 8*time.Second)
	return u, err
}
