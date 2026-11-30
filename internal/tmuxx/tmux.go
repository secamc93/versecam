// Package tmuxx: los wrappers de tmux del panel. Agentes, shells y servicios
// viven en sesiones tmux; este paquete es la unica puerta hacia ellas.
package tmuxx

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"versecam/internal/execx"
)

// Run ejecuta un comando tmux con timeout.
func Run(args ...string) (string, error) {
	return execx.RunTimeout(10*time.Second, "", "tmux", args...)
}

// tmuxSessions se cachea ~1s: el render a 7fps y el refresco por worker la
// consultan constantemente. Crear o matar sesiones invalida el cache.
var (
	sessListMu sync.Mutex
	sessList   []string
	sessListAt time.Time
)

func SessionsInvalidate() {
	sessListMu.Lock()
	sessListAt = time.Time{}
	sessListMu.Unlock()
}

func Sessions() []string {
	sessListMu.Lock()
	defer sessListMu.Unlock()
	if time.Since(sessListAt) < time.Second {
		return sessList
	}
	out, err := Run("list-sessions", "-F", "#{session_name}")
	if err != nil {
		sessList, sessListAt = nil, time.Now()
		return nil
	}
	var sessions []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			sessions = append(sessions, line)
		}
	}
	sessList, sessListAt = sessions, time.Now()
	return sessions
}

// exact fuerza coincidencia EXACTA en targets de SESION (has-session,
// kill-session): sin el "=", tmux resuelve por prefijo.
func exact(session string) string {
	return "=" + session
}

// Exists verifica el nombre EXACTO contra la lista de sesiones: los comandos
// de pane (capture, display) no aceptan "=" y resuelven por prefijo, asi que
// una sesion apagada puede "prestarse" la de un worker si no se valida antes.
func Exists(session string) bool {
	for _, name := range Sessions() {
		if name == session {
			return true
		}
	}
	return false
}

func HasSession(name string) bool {
	_, err := Run("has-session", "-t", exact(name))
	return err == nil
}

// tmuxCapture usa -J para unir las lineas partidas por el ancho del pane y
// descarta el relleno vacio del final: un pane de 50 filas casi siempre trae
// decenas de lineas en blanco despues del contenido real.
func Capture(session string, lines int) string {
	if !Exists(session) {
		return ""
	}
	out, err := Run("capture-pane", "-p", "-J", "-t", session, "-S", fmt.Sprintf("-%d", lines))
	if err != nil {
		return ""
	}
	rows := strings.Split(out, "\n")
	last := len(rows)
	for last > 0 && strings.TrimSpace(rows[last-1]) == "" {
		last--
	}
	return strings.Join(rows[:last], "\n")
}

// tmuxCaptureColor conserva los codigos SGR del pane para que el visor
// muestre los mismos colores que la terminal.
func CaptureColor(session string, lines int) string {
	if !Exists(session) {
		return ""
	}
	out, err := Run("capture-pane", "-p", "-e", "-J", "-t", session, "-S", fmt.Sprintf("-%d", lines))
	if err != nil {
		return ""
	}
	rows := strings.Split(out, "\n")
	last := len(rows)
	for last > 0 && strings.TrimSpace(StripSGR(rows[last-1])) == "" {
		last--
	}
	return strings.Join(rows[:last], "\n")
}

// CaptureTarget captura un destino cualquiera de tmux, incluido un pane
// concreto ("sesion:ventana.pane"). Es lo que hace falta para leer los logs de
// un servicio que alguien levanto en una ventana ajena al panel; a diferencia
// de CaptureColor no valida contra la lista de sesiones, porque el destino no
// es un nombre de sesion.
func CaptureTarget(target string, lines int) string {
	out, err := Run("capture-pane", "-p", "-e", "-J", "-t", target, "-S", fmt.Sprintf("-%d", lines))
	if err != nil {
		return ""
	}
	rows := strings.Split(out, "\n")
	last := len(rows)
	for last > 0 && strings.TrimSpace(StripSGR(rows[last-1])) == "" {
		last--
	}
	return strings.Join(rows[:last], "\n")
}

// tmuxScreenAndCursor trae en UN solo subproceso la pantalla visible del pane
// (sin scrollback, con colores, filas 1 a 1 contra el pane) y la posicion del
// cursor: la primera linea de la salida es el cursor y el resto la pantalla.
func ScreenAndCursor(session string) (lines []string, x, y int, visible bool) {
	v := ScreenScrolled(session, 0)
	return v.Lines, v.X, v.Y, v.Visible
}

// View es una pantalla del pane desplazada Back lineas hacia el historial.
type View struct {
	Lines   []string
	X, Y    int
	Visible bool // cursor visible (siempre false si Back > 0)
	Hist    int  // lineas de historial disponibles
	Alt     bool // pantalla alterna (vim, less...): no hay historial que mostrar
	Mouse   bool // la app pidio eventos de mouse (Claude Code, vim con mouse=a...)
	SGR     bool // y los quiere en formato SGR (\e[<b;x;yM)
	Back    int  // desplazamiento aplicado, recortado a [0, Hist]
}

// ScreenScrolled es ScreenAndCursor con desplazamiento: back=0 es la pantalla
// viva; back=N muestra la ventana de la misma altura N lineas mas arriba,
// sacada del historial de tmux (como la rueda en cualquier terminal).
func ScreenScrolled(session string, back int) View {
	var v View
	if !Exists(session) {
		return v
	}
	if back <= 0 {
		out, err := Run("display-message", "-p", "-t", session,
			"#{cursor_x} #{cursor_y} #{cursor_flag} #{history_size} #{alternate_on} "+mouseFlags,
			";", "capture-pane", "-p", "-e", "-t", session)
		if err != nil {
			return v
		}
		head, rest, _ := strings.Cut(out, "\n")
		var flag, alt int
		var m [4]int
		fmt.Sscan(strings.TrimSpace(head), &v.X, &v.Y, &flag, &v.Hist, &alt, &m[0], &m[1], &m[2], &m[3])
		v.Visible, v.Alt = flag == 1, alt == 1
		v.Mouse, v.SGR = m[0]+m[1]+m[2] > 0, m[3] == 1
		v.Lines = trimLastEmpty(strings.Split(rest, "\n"))
		return v
	}
	head, err := Run("display-message", "-p", "-t", session,
		"#{history_size} #{alternate_on} #{pane_height} "+mouseFlags)
	if err != nil {
		return v
	}
	var alt, height int
	var m [4]int
	fmt.Sscan(strings.TrimSpace(head), &v.Hist, &alt, &height, &m[0], &m[1], &m[2], &m[3])
	v.Alt = alt == 1
	v.Mouse, v.SGR = m[0]+m[1]+m[2] > 0, m[3] == 1
	if back > v.Hist {
		back = v.Hist
	}
	v.Back = back
	// -S/-E cuentan desde la primera fila visible (0); el historial es negativo.
	out, err := Run("capture-pane", "-p", "-e", "-t", session,
		"-S", strconv.Itoa(-back), "-E", strconv.Itoa(height-1-back))
	if err != nil {
		return v
	}
	v.Lines = trimLastEmpty(strings.Split(out, "\n"))
	return v
}

const mouseFlags = "#{mouse_any_flag} #{mouse_standard_flag} #{mouse_button_flag} #{mouse_sgr_flag}"

// trimLastEmpty quita el salto final de capture-pane: sin eso un pane de 52
// filas llega con 53 y al anclar la vista abajo se pierde la primera.
func trimLastEmpty(lines []string) []string {
	if n := len(lines); n > 0 && lines[n-1] == "" {
		return lines[:n-1]
	}
	return lines
}

var sgrPattern = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func StripSGR(s string) string {
	return sgrPattern.ReplaceAllString(s, "")
}

func PanePID(session string) string {
	if !Exists(session) {
		return ""
	}
	out, err := Run("list-panes", "-t", session, "-F", "#{pane_pid}")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.Split(out, "\n")[0])
}

// tmuxSessionStarted devuelve el epoch en el que se creo la sesion.
func SessionStarted(session string) int64 {
	out, err := Run("display-message", "-p", "-t", session, "#{session_created}")
	if err != nil {
		return 0
	}
	var epoch int64
	fmt.Sscan(strings.TrimSpace(out), &epoch)
	return epoch
}

// tmuxSessionActivity devuelve el epoch de la ultima actividad del pane.
func SessionActivity(session string) int64 {
	out, err := Run("display-message", "-p", "-t", session, "#{session_activity}")
	if err != nil {
		return 0
	}
	var epoch int64
	fmt.Sscan(strings.TrimSpace(out), &epoch)
	return epoch
}

func Kill(session string) error {
	_, _ = Run("send-keys", "-t", session, "C-c")
	time.Sleep(300 * time.Millisecond)
	_, err := Run("kill-session", "-t", exact(session))
	SessionsInvalidate()
	return err
}

// SetUserOption guarda un dato propio de versecam en la sesion (opcion de
// usuario de tmux, "@nombre"). Vive y muere con la sesion: no hay que
// limpiar nada cuando el agente se cierra.
func SetUserOption(session, name, value string) error {
	// "=sesion:" = sesion EXACTA (set-option no acepta "=" sin los dos puntos).
	_, err := Run("set-option", "-t", exact(session)+":", "@"+name, value)
	return err
}

// UserOptions lee varias opciones de usuario de la sesion en UNA llamada a
// tmux (se consulta cada pocos segundos por agente). Las que no existan
// vuelven vacias.
func UserOptions(session string, names ...string) map[string]string {
	out := make(map[string]string, len(names))
	if len(names) == 0 || !Exists(session) {
		return out
	}
	parts := make([]string, len(names))
	for i, name := range names {
		parts[i] = "#{@" + name + "}"
	}
	raw, err := Run("display-message", "-p", "-t", session, strings.Join(parts, "\x1f"))
	if err != nil {
		return out
	}
	values := strings.Split(strings.TrimRight(raw, "\n"), "\x1f")
	for i, name := range names {
		if i < len(values) {
			out[name] = values[i]
		}
	}
	return out
}
