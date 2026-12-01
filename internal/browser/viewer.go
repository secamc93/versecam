package browser

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
	"versecam/internal/clip"
)

// Viewer es la vista BR de un worker: sigue una pestaña del navegador por
// screencast (cuadros JPEG) y le reenvia el input del usuario.
type Viewer struct {
	ws, worker string
	port       int

	mu       sync.Mutex
	conn     *Conn
	active   string // targetId que se esta mirando
	seen     map[string]bool
	tabs     []Target
	frame    []byte
	seq      int64
	url      string
	width    int
	height   int
	zoom     float64 // zoom de la pagina (1 = 100 %), como Ctrl+/- de Chrome
	zoomJS   string  // id del script que reaplica el zoom en cada carga
	lastSeen time.Time
	lastTabs time.Time
	// Pagina local (file://) que se esta viendo y su ultima modificacion:
	// si el archivo cambia en disco, la vista se recarga sola.
	watchPath string
	watchMod  time.Time
}

var (
	viewersMu sync.Mutex
	viewers   = map[string]*Viewer{}
)

// Get devuelve (creando si hace falta) el visor del worker y se asegura de
// que el navegador este corriendo.
func Get(ws, worker string) (*Viewer, error) {
	port, err := Ensure(ws, worker)
	if err != nil {
		return nil, err
	}
	key := ws + "/" + worker
	viewersMu.Lock()
	v := viewers[key]
	if v == nil {
		v = &Viewer{ws: ws, worker: worker, port: port, seen: map[string]bool{}, width: 1280, height: 800, zoom: 1}
		viewers[key] = v
	}
	v.port = port
	viewersMu.Unlock()
	v.mu.Lock()
	v.lastSeen = time.Now()
	v.mu.Unlock()
	return v, nil
}

// Release apaga la conexion (no el navegador) de los visores sin uso.
func init() {
	go func() {
		for range time.Tick(20 * time.Second) {
			viewersMu.Lock()
			for _, v := range viewers {
				v.mu.Lock()
				if v.conn != nil && time.Since(v.lastSeen) > time.Minute {
					v.conn.Close()
					v.conn = nil
				}
				v.mu.Unlock()
			}
			viewersMu.Unlock()
		}
	}()
}

// State: lo que necesita la vista para pintar barra de URL y pestañas.
type State struct {
	Port   int      `json:"port"`
	Active string   `json:"active"`
	URL    string   `json:"url"`
	Title  string   `json:"title"`
	Seq    int64    `json:"seq"`
	Tabs   []Target `json:"tabs"`
	Width  int      `json:"width"`
	Height int      `json:"height"`
	Zoom   float64  `json:"zoom"`
}

// Sync refresca las pestañas, sigue las nuevas (la que abrio el agente pasa a
// ser la activa) y se asegura de tener el screencast corriendo.
//
// zoom escala la pagina como Ctrl+/- de Chrome (ver applyZoom).
func (v *Viewer) Sync(width, height int, zoom float64) (State, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.lastSeen = time.Now()
	if time.Since(v.lastTabs) > 700*time.Millisecond || v.conn == nil {
		tabs, err := Pages(v.port)
		if err != nil {
			return State{}, err
		}
		v.lastTabs = time.Now()
		v.tabs = tabs
		follow := ""
		for _, t := range tabs {
			if !v.seen[t.ID] {
				if len(v.seen) > 0 && follow == "" {
					follow = t.ID // pestaña nueva: la mas reciente primero
				}
				v.seen[t.ID] = true
			}
		}
		exists := false
		for _, t := range tabs {
			if t.ID == v.active {
				exists = true
			}
		}
		if follow != "" {
			v.active = follow
		} else if !exists {
			v.active = ""
			if len(tabs) > 0 {
				v.active = tabs[0].ID
			}
		}
	}
	if zoom < 0.25 || zoom > 5 {
		zoom = v.zoom
	}
	if width >= 200 && height >= 150 && (width != v.width || height != v.height) {
		v.width, v.height = width, height
		if v.conn != nil {
			v.applySize()
		}
	}
	if zoom != v.zoom {
		v.zoom = zoom
		if v.conn != nil {
			v.applyZoom()
		}
	}
	if v.active != "" && (v.conn == nil || v.connTarget() != v.active) {
		if err := v.attach(); err != nil {
			return v.state(), err
		}
	}
	v.reloadIfFileChanged()
	return v.state(), nil
}

// reloadIfFileChanged: con una pagina local (file://) abierta, si el archivo
// cambio en disco (p.ej. lo edito el agente) se recarga sola. Asi el usuario
// ve en vivo lo que la IA va editando. Solo corre mientras alguien mira la
// vista (Sync lo llama el panel cada segundo).
func (v *Viewer) reloadIfFileChanged() {
	if v.conn == nil || !strings.HasPrefix(v.url, "file://") {
		v.watchPath = ""
		return
	}
	u, err := url.Parse(v.url)
	if err != nil {
		return
	}
	fi, err := os.Stat(u.Path)
	if err != nil {
		return
	}
	if u.Path != v.watchPath {
		v.watchPath, v.watchMod = u.Path, fi.ModTime()
		return
	}
	if fi.ModTime().Equal(v.watchMod) {
		return
	}
	v.watchMod = fi.ModTime()
	_ = v.conn.Send("Page.reload", map[string]any{"ignoreCache": true})
}

func (v *Viewer) state() State {
	st := State{Port: v.port, Active: v.active, URL: v.url, Seq: v.seq, Tabs: v.tabs, Width: v.width, Height: v.height, Zoom: v.zoom}
	for _, t := range v.tabs {
		if t.ID == v.active {
			st.Title = t.Title
			if st.URL == "" {
				st.URL = t.URL
			}
		}
	}
	if st.Tabs == nil {
		st.Tabs = []Target{}
	}
	return st
}

var connTargets sync.Map // *Conn -> targetId

func (v *Viewer) connTarget() string {
	if v.conn == nil {
		return ""
	}
	id, _ := connTargets.Load(v.conn)
	s, _ := id.(string)
	select {
	case <-v.conn.Done():
		return ""
	default:
	}
	return s
}

// attach se conecta a la pestaña activa y arranca su screencast.
func (v *Viewer) attach() error {
	if v.conn != nil {
		v.conn.Close()
		v.conn = nil
	}
	var target *Target
	for i := range v.tabs {
		if v.tabs[i].ID == v.active {
			target = &v.tabs[i]
		}
	}
	if target == nil || target.WS == "" {
		return errors.New("pestaña sin depurador")
	}
	conn, err := Dial(target.WS)
	if err != nil {
		return err
	}
	connTargets.Store(conn, target.ID)
	v.url = target.URL
	conn.OnEvent = func(method string, params json.RawMessage) { v.onEvent(conn, method, params) }
	v.conn = conn
	_, _ = conn.Call("Page.enable", nil, 3*time.Second)
	v.zoomJS = ""
	v.applySize()
	v.applyZoom()
	return nil
}

// applyZoom: zoom CSS sobre <html>, reaplicado en cada carga. El cuadro sigue
// saliendo a la resolucion del panel (nitido) y los clics quedan 1:1; con
// deviceScaleFactor el screencast headless sale a px CSS y se ve borroso.
func (v *Viewer) applyZoom() {
	c := v.conn
	if v.zoomJS != "" {
		_ = c.Send("Page.removeScriptToEvaluateOnNewDocument", map[string]any{"identifier": v.zoomJS})
		v.zoomJS = ""
	}
	js := zoomJS(v.zoom)
	if v.zoom != 1 && v.zoom > 0 {
		raw, err := c.Call("Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": js}, 2*time.Second)
		if err == nil {
			var r struct {
				Identifier string `json:"identifier"`
			}
			_ = json.Unmarshal(raw, &r)
			v.zoomJS = r.Identifier
		}
	}
	_ = c.Send("Runtime.evaluate", map[string]any{"expression": js})
}

// zoomJS pone (o quita, con z = 1) una hoja adoptada con html{zoom}: no
// depende de que <head> exista todavia al empezar a cargar.
func zoomJS(z float64) string {
	return fmt.Sprintf(`(() => {
  const keep = document.adoptedStyleSheets.filter(s => !s.__vcZoom);
  if (%[1]g === 1) { document.adoptedStyleSheets = keep; return; }
  const s = new CSSStyleSheet(); s.__vcZoom = true;
  s.replaceSync("html { zoom: %[1]g !important; }");
  document.adoptedStyleSheets = [...keep, s];
})()`, z)
}

func (v *Viewer) applySize() {
	c := v.conn
	_ = c.Send("Emulation.setDeviceMetricsOverride", map[string]any{
		"width": v.width, "height": v.height, "deviceScaleFactor": 1, "mobile": false,
	})
	_ = c.Send("Page.stopScreencast", nil)
	_ = c.Send("Page.startScreencast", map[string]any{
		"format": "jpeg", "quality": 72, "maxWidth": v.width, "maxHeight": v.height, "everyNthFrame": 1,
	})
}

func (v *Viewer) onEvent(conn *Conn, method string, params json.RawMessage) {
	switch method {
	case "Page.screencastFrame":
		var p struct {
			Data      string `json:"data"`
			SessionID int    `json:"sessionId"`
		}
		if json.Unmarshal(params, &p) != nil {
			return
		}
		_ = conn.Send("Page.screencastFrameAck", map[string]any{"sessionId": p.SessionID})
		img, err := base64.StdEncoding.DecodeString(p.Data)
		if err != nil {
			return
		}
		v.mu.Lock()
		if v.conn == conn {
			v.frame = img
			v.seq++
		}
		v.mu.Unlock()
	case "Page.frameNavigated":
		var p struct {
			Frame struct {
				ParentID string `json:"parentId"`
				URL      string `json:"url"`
			} `json:"frame"`
		}
		if json.Unmarshal(params, &p) == nil && p.Frame.ParentID == "" {
			v.mu.Lock()
			if v.conn == conn {
				v.url = p.Frame.URL
				v.lastTabs = time.Time{} // refrescar titulos
			}
			v.mu.Unlock()
		}
	}
}

// Frame devuelve el ultimo cuadro y su numero.
func (v *Viewer) Frame() ([]byte, int64) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.lastSeen = time.Now()
	return v.frame, v.seq
}

// Input aplica una accion del usuario sobre la pestaña activa.
func (v *Viewer) Input(kind string, args map[string]string) error {
	v.mu.Lock()
	c := v.conn
	port := v.port
	v.mu.Unlock()
	num := func(k string) float64 {
		var f float64
		_ = json.Unmarshal([]byte(args[k]), &f)
		return f
	}
	switch kind {
	case "tab":
		v.mu.Lock()
		v.active = args["target"]
		v.mu.Unlock()
		return nil
	case "newtab":
		u := normalizeURL(args["url"])
		if u == "" {
			u = "about:blank"
		}
		t, err := NewPage(port, u)
		if err == nil {
			v.mu.Lock()
			v.seen[t.ID] = true
			v.active = t.ID
			v.lastTabs = time.Time{}
			v.mu.Unlock()
		}
		return err
	case "closetab":
		err := ClosePage(port, args["target"])
		v.mu.Lock()
		v.lastTabs = time.Time{}
		v.mu.Unlock()
		return err
	}
	if c == nil {
		return errors.New("navegador sin conectar")
	}
	switch kind {
	case "nav":
		u := normalizeURL(args["url"])
		if u == "" {
			return errors.New("url vacia")
		}
		_, err := c.Call("Page.navigate", map[string]any{"url": u}, 5*time.Second)
		return err
	case "back", "forward":
		expr := "history.back()"
		if kind == "forward" {
			expr = "history.forward()"
		}
		return c.Send("Runtime.evaluate", map[string]any{"expression": expr})
	case "reload":
		return c.Send("Page.reload", map[string]any{"ignoreCache": false})
	case "click":
		x, y := num("x"), num("y")
		_ = c.Send("Input.dispatchMouseEvent", map[string]any{"type": "mouseMoved", "x": x, "y": y})
		_ = c.Send("Input.dispatchMouseEvent", map[string]any{"type": "mousePressed", "x": x, "y": y, "button": "left", "clickCount": 1})
		return c.Send("Input.dispatchMouseEvent", map[string]any{"type": "mouseReleased", "x": x, "y": y, "button": "left", "clickCount": 1})
	case "down", "up":
		// Clic partido (presionar / soltar) para poder arrastrar y seleccionar
		// texto. n = clickCount: 2 selecciona la palabra, 3 la linea.
		x, y := num("x"), num("y")
		n := int(num("n"))
		if n < 1 {
			n = 1
		}
		typ := "mousePressed"
		if kind == "up" {
			typ = "mouseReleased"
		} else {
			_ = c.Send("Input.dispatchMouseEvent", map[string]any{"type": "mouseMoved", "x": x, "y": y})
		}
		return c.Send("Input.dispatchMouseEvent", map[string]any{"type": typ, "x": x, "y": y, "button": "left", "buttons": 1, "clickCount": n})
	case "drag":
		return c.Send("Input.dispatchMouseEvent", map[string]any{"type": "mouseMoved", "x": num("x"), "y": num("y"), "button": "left", "buttons": 1})
	case "move":
		return c.Send("Input.dispatchMouseEvent", map[string]any{"type": "mouseMoved", "x": num("x"), "y": num("y")})
	case "wheel":
		return c.Send("Input.dispatchMouseEvent", map[string]any{"type": "mouseWheel", "x": num("x"), "y": num("y"),
			"deltaX": num("dx"), "deltaY": num("dy")})
	case "text":
		return c.Send("Input.insertText", map[string]any{"text": args["s"]})
	case "edit":
		e, ok := editCmds[args["cmd"]]
		if !ok {
			return errors.New("comando de edicion no soportado: " + args["cmd"])
		}
		down := map[string]any{"type": "rawKeyDown", "key": e.key, "code": e.code, "windowsVirtualKeyCode": e.vk,
			"modifiers": 2, "commands": []string{e.cmd}}
		_ = c.Send("Input.dispatchKeyEvent", down)
		return c.Send("Input.dispatchKeyEvent", map[string]any{"type": "keyUp", "key": e.key, "code": e.code, "windowsVirtualKeyCode": e.vk, "modifiers": 2})
	case "key":
		k, ok := keyDefs[args["key"]]
		if !ok {
			return errors.New("tecla no soportada: " + args["key"])
		}
		mods := 0
		if args["shift"] == "1" {
			mods |= 8
		}
		if args["ctrl"] == "1" {
			mods |= 2
		}
		down := map[string]any{"type": "keyDown", "key": k.key, "code": k.code, "windowsVirtualKeyCode": k.vk, "modifiers": mods}
		if k.text != "" {
			down["text"] = k.text
		}
		_ = c.Send("Input.dispatchKeyEvent", down)
		return c.Send("Input.dispatchKeyEvent", map[string]any{"type": "keyUp", "key": k.key, "code": k.code, "windowsVirtualKeyCode": k.vk, "modifiers": mods})
	}
	return errors.New("accion desconocida: " + kind)
}

// selectionJS devuelve el texto seleccionado: dentro de un input/textarea
// (su seleccion no aparece en getSelection) o en la pagina.
const selectionJS = `(() => {
  const a = document.activeElement;
  if (a && (a.tagName === "INPUT" || a.tagName === "TEXTAREA") && typeof a.selectionStart === "number")
    return a.value.slice(a.selectionStart, a.selectionEnd);
  return String(window.getSelection() || "");
})()`

// Clipboard hace copiar/cortar/pegar entre la pagina y el portapapeles del
// SISTEMA: el del Chrome headless esta aislado y Ctrl+C/V nativos no salen
// de el. Devuelve cuantos caracteres se copiaron o pegaron.
func (v *Viewer) Clipboard(kind string) (int, error) {
	v.mu.Lock()
	c := v.conn
	v.mu.Unlock()
	if c == nil {
		return 0, errors.New("navegador sin conectar")
	}
	switch kind {
	case "copy", "cut":
		raw, err := c.Call("Runtime.evaluate", map[string]any{"expression": selectionJS, "returnByValue": true}, 3*time.Second)
		if err != nil {
			return 0, err
		}
		var res struct {
			Result struct {
				Value string `json:"value"`
			} `json:"result"`
		}
		_ = json.Unmarshal(raw, &res)
		text := res.Result.Value
		if text == "" {
			return 0, nil
		}
		if err := clip.Write(text); err != nil {
			return 0, err
		}
		if kind == "cut" {
			// Borra la seleccion (solo hace algo en campos editables).
			k := keyDefs["Delete"]
			_ = c.Send("Input.dispatchKeyEvent", map[string]any{"type": "keyDown", "key": k.key, "code": k.code, "windowsVirtualKeyCode": k.vk})
			_ = c.Send("Input.dispatchKeyEvent", map[string]any{"type": "keyUp", "key": k.key, "code": k.code, "windowsVirtualKeyCode": k.vk})
		}
		return len([]rune(text)), nil
	case "paste":
		text, err := clip.Read()
		if err != nil {
			return 0, err
		}
		if text == "" {
			return 0, nil
		}
		return len([]rune(text)), c.Send("Input.insertText", map[string]any{"text": text})
	}
	return 0, errors.New("accion de portapapeles desconocida: " + kind)
}

// editCmds: Ctrl+A/Z/Y como comandos de edicion nativos de Chrome (un
// keyDown pelado con Ctrl no los dispara en headless).
var editCmds = map[string]struct {
	key, code, cmd string
	vk             int
}{
	"selectAll": {"a", "KeyA", "selectAll", 65},
	"undo":      {"z", "KeyZ", "undo", 90},
	"redo":      {"y", "KeyY", "redo", 89},
}

type keyDef struct {
	key, code, text string
	vk              int
}

var keyDefs = map[string]keyDef{
	"Enter":      {"Enter", "Enter", "\r", 13},
	"Backspace":  {"Backspace", "Backspace", "", 8},
	"Tab":        {"Tab", "Tab", "", 9},
	"Escape":     {"Escape", "Escape", "", 27},
	"Delete":     {"Delete", "Delete", "", 46},
	"ArrowLeft":  {"ArrowLeft", "ArrowLeft", "", 37},
	"ArrowUp":    {"ArrowUp", "ArrowUp", "", 38},
	"ArrowRight": {"ArrowRight", "ArrowRight", "", 39},
	"ArrowDown":  {"ArrowDown", "ArrowDown", "", 40},
	"Home":       {"Home", "Home", "", 36},
	"End":        {"End", "End", "", 35},
	"PageUp":     {"PageUp", "PageUp", "", 33},
	"PageDown":   {"PageDown", "PageDown", "", 34},
}

// normalizeURL: "localhost:3000" -> "http://localhost:3000"; un texto sin
// punto ni esquema se busca.
func normalizeURL(raw string) string {
	u := strings.TrimSpace(raw)
	if u == "" {
		return ""
	}
	if strings.Contains(u, "://") || strings.HasPrefix(u, "about:") || strings.HasPrefix(u, "data:") {
		return u
	}
	if strings.HasPrefix(u, "localhost") || strings.HasPrefix(u, "127.") || strings.HasPrefix(u, ":") {
		if strings.HasPrefix(u, ":") {
			u = "localhost" + u
		}
		return "http://" + u
	}
	if !strings.Contains(u, ".") || strings.Contains(u, " ") {
		return "https://www.google.com/search?q=" + url.QueryEscape(u)
	}
	return "https://" + u
}
