package android

// Telefono fisico (USB o Wi-Fi) en vez del emulador del worktree. Pensado
// para quien prueba en SU Android: se empareja una vez por Wi-Fi (adb pair),
// se conecta (adb connect) y se ata al worktree. Desde ahi el panel Android y
// las herramientas android_* del MCP lo manejan igual que al emulador.
//
// El emulador expone gRPC (pantalla en stream, toques con presion); un
// telefono solo tiene adb, asi que phoneScreen hace lo mismo con screencap e
// input. Es mas lento (un cuadro cada ~0.5-1 s por Wi-Fi), suficiente para
// probar flujos.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// PhoneInfo: un dispositivo que adb ve.
type PhoneInfo struct {
	Serial   string `json:"serial"`
	State    string `json:"state"` // device, unauthorized, offline
	Model    string `json:"model,omitempty"`
	Emulator bool   `json:"emulator"`
	WiFi     bool   `json:"wifi"`
}

// Phones lista lo que adb ve (telefonos y emuladores).
func Phones() ([]PhoneInfo, error) {
	out, err := adbGlobal(10*time.Second, "devices", "-l")
	if err != nil {
		return nil, err
	}
	return parseDevices(out), nil
}

func parseDevices(out string) []PhoneInfo {
	var list []PhoneInfo
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || strings.HasPrefix(line, "List of devices") || strings.HasPrefix(line, "*") {
			continue
		}
		p := PhoneInfo{Serial: fields[0], State: fields[1]}
		for _, f := range fields[2:] {
			if v, ok := strings.CutPrefix(f, "model:"); ok {
				p.Model = strings.ReplaceAll(v, "_", " ")
			}
		}
		p.Emulator = strings.HasPrefix(p.Serial, "emulator-")
		p.WiFi = strings.Contains(p.Serial, ":") || strings.Contains(p.Serial, "._adb-tls-connect.")
		list = append(list, p)
	}
	return list
}

// phoneState: el estado del serial en adb ("" si no esta).
func phoneState(serial string) string {
	list, err := Phones()
	if err != nil {
		return ""
	}
	for _, p := range list {
		if p.Serial == serial {
			return p.State
		}
	}
	return ""
}

// Pair empareja por Wi-Fi (Android 11+: Opciones de desarrollador >
// Depuracion inalambrica > Vincular con codigo). hostPort y code son los que
// muestra ESA pantalla; el puerto de conexion es otro (el de la pantalla
// principal de Depuracion inalambrica).
func Pair(hostPort, code string) (string, error) {
	hostPort, code = strings.TrimSpace(hostPort), strings.TrimSpace(code)
	if hostPort == "" || code == "" {
		return "", errors.New("faltan ip:puerto y codigo de vinculacion")
	}
	out, err := adbGlobal(30*time.Second, "pair", hostPort, code)
	out = strings.TrimSpace(out)
	if err != nil || !strings.Contains(strings.ToLower(out), "successfully paired") {
		if out == "" && err != nil {
			out = err.Error()
		}
		return out, fmt.Errorf("no se pudo emparejar: %s", out)
	}
	return out, nil
}

// Connect conecta un telefono ya emparejado por ip:puerto.
func Connect(hostPort string) (string, error) {
	hostPort = strings.TrimSpace(hostPort)
	if hostPort == "" {
		return "", errors.New("falta ip:puerto")
	}
	out, err := adbGlobal(20*time.Second, "connect", hostPort)
	out = strings.TrimSpace(out)
	low := strings.ToLower(out)
	if err != nil || !(strings.Contains(low, "connected to") || strings.Contains(low, "already connected")) {
		if out == "" && err != nil {
			out = err.Error()
		}
		return out, fmt.Errorf("no se pudo conectar: %s", out)
	}
	return out, nil
}

// AttachPhone ata el telefono serial al worktree: apaga el emulador del
// worktree si estaba encendido y desde ahi el panel y el MCP usan el
// telefono. El serial debe estar en "device" (conectado y autorizado).
func AttachPhone(ws, worker, serial string) (Instance, error) {
	serial = strings.TrimSpace(serial)
	var inst Instance
	var model string
	list, err := Phones()
	if err != nil {
		return inst, err
	}
	found := false
	for _, p := range list {
		if p.Serial != serial {
			continue
		}
		found = true
		if p.Emulator {
			return inst, errors.New(serial + " es un emulador, no un telefono")
		}
		if p.State != "device" {
			return inst, fmt.Errorf("%s esta %q: desbloquea el telefono y acepta la depuracion", serial, p.State)
		}
		model = p.Model
	}
	if !found {
		return inst, fmt.Errorf("adb no ve %s (conectalo primero)", serial)
	}
	err = withLock(filepath.Join(Dir(ws, worker), "lock"), func() error {
		if cur, ok := Load(ws, worker); ok && cur.Phone == "" {
			if err := stopInstance(cur); err != nil {
				return err
			}
		}
		if model == "" {
			model = "telefono"
		}
		inst = Instance{AVD: model, Phone: serial, Started: time.Now()}
		raw, _ := json.MarshalIndent(inst, "", "  ")
		return os.WriteFile(statePath(ws, worker), raw, 0o600)
	})
	return inst, err
}

// DetachPhone suelta el telefono del worktree (no lo desconecta de adb): la
// proxima vez el worktree vuelve a usar su emulador.
func DetachPhone(ws, worker string) (bool, error) {
	detached := false
	err := withLock(filepath.Join(Dir(ws, worker), "lock"), func() error {
		inst, ok := rawState(statePath(ws, worker))
		if !ok || inst.Phone == "" {
			return nil
		}
		detached = true
		return os.Remove(statePath(ws, worker))
	})
	return detached, err
}

// AttachedPhone: el telefono atado al worktree, responda o no.
func AttachedPhone(ws, worker string) (Instance, bool) {
	inst, ok := rawState(statePath(ws, worker))
	return inst, ok && inst.Phone != ""
}

func rawState(path string) (Instance, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Instance{}, false
	}
	var inst Instance
	if json.Unmarshal(raw, &inst) != nil {
		return Instance{}, false
	}
	return inst, true
}

// reconnectPhone: un telefono por Wi-Fi se cae (pantalla apagada, cambio de
// red). Un adb connect lo recupera si sigue en la misma red.
func reconnectPhone(inst Instance) bool {
	if !strings.Contains(inst.Phone, ":") {
		return false
	}
	_, _ = Connect(inst.Phone)
	return phoneState(inst.Phone) == "device"
}

// --- pantalla por adb -------------------------------------------------------

// phoneScreen cumple screen con adb. Los toques del panel y del MCP llegan
// como dedo abajo / movimientos / dedo arriba (lo que da el gRPC); adb solo
// sabe tap y swipe, asi que se acumula el gesto y se manda al levantar.
type phoneScreen struct {
	serial string

	mu      sync.Mutex
	down    bool
	x0, y0  int
	x1, y1  int
	downAt  time.Time
	lastCRC uint32
}

func newPhoneScreen(serial string) *phoneScreen { return &phoneScreen{serial: serial} }

func (p *phoneScreen) capture() (image.Image, error) {
	out, err := adb(p.serial, 20*time.Second, "exec-out", "screencap -p")
	if err != nil {
		return nil, err
	}
	img, err := png.Decode(bytes.NewReader([]byte(out)))
	if err != nil {
		return nil, fmt.Errorf("captura del telefono ilegible: %w", err)
	}
	return img, nil
}

// Screenshot: con imgPNG solo importan el tamaño y la rotacion (Size); con
// imgRGB888, el cuadro escalado a width x height.
func (p *phoneScreen) Screenshot(format, width, height int) (Frame, error) {
	img, err := p.capture()
	if err != nil {
		return Frame{}, err
	}
	b := img.Bounds()
	f := Frame{Format: format, Width: b.Dx(), Height: b.Dy()}
	if b.Dx() > b.Dy() {
		f.Rotation = 1
	}
	if format != imgRGB888 {
		return f, nil
	}
	if width <= 0 || height <= 0 {
		width, height = b.Dx(), b.Dy()
	}
	f.Width, f.Height = width, height
	f.Data = scaleRGB(img, width, height)
	return f, nil
}

// scaleRGB: vecino mas cercano a RGB888 (rapido; el panel ya es pequeño).
func scaleRGB(img image.Image, w, h int) []byte {
	b := img.Bounds()
	out := make([]byte, 0, w*h*3)
	for y := 0; y < h; y++ {
		sy := b.Min.Y + y*b.Dy()/h
		for x := 0; x < w; x++ {
			sx := b.Min.X + x*b.Dx()/w
			r, g, bl, _ := img.At(sx, sy).RGBA()
			out = append(out, byte(r>>8), byte(g>>8), byte(bl>>8))
		}
	}
	return out
}

// StreamScreenshots: sondeo de screencap; solo entrega cuadros que cambian.
func (p *phoneScreen) StreamScreenshots(ctx context.Context, format, width, height int, fn func(Frame)) error {
	for ctx.Err() == nil {
		f, err := p.Screenshot(format, width, height)
		if err != nil {
			return err
		}
		sum := crc32.ChecksumIEEE(f.Data)
		p.mu.Lock()
		changed := sum != p.lastCRC
		p.lastCRC = sum
		p.mu.Unlock()
		if changed {
			fn(f)
		}
		select {
		case <-ctx.Done():
		case <-time.After(250 * time.Millisecond):
		}
	}
	return ctx.Err()
}

func (p *phoneScreen) Touch(x, y, _, pressure int) error {
	p.mu.Lock()
	if pressure > 0 {
		if !p.down {
			p.down, p.x0, p.y0, p.downAt = true, x, y, time.Now()
		}
		p.x1, p.y1 = x, y
		p.mu.Unlock()
		return nil
	}
	if !p.down {
		p.mu.Unlock()
		return nil
	}
	x0, y0, held := p.x0, p.y0, time.Since(p.downAt)
	p.down = false
	p.mu.Unlock()
	cmd := gestureCmd(x0, y0, x, y, held)
	_, err := adb(p.serial, 10*time.Second, "shell", cmd)
	return err
}

// gestureCmd: tap si el dedo casi no se movio y fue corto; si no, swipe
// (un swipe sin moverse es una pulsacion larga).
func gestureCmd(x0, y0, x1, y1 int, held time.Duration) string {
	moved := absInt(x1-x0) > 8 || absInt(y1-y0) > 8
	if !moved && held < 400*time.Millisecond {
		return fmt.Sprintf("input tap %d %d", x0, y0)
	}
	ms := int(held / time.Millisecond)
	if ms < 80 {
		ms = 80
	}
	if ms > 3000 {
		ms = 3000
	}
	return fmt.Sprintf("input swipe %d %d %d %d %d", x0, y0, x1, y1, ms)
}

// domKeycodes: nombres DOM (los de KeyName) -> keycodes de Android.
var domKeycodes = map[string]string{
	"GoBack": "KEYCODE_BACK", "GoHome": "KEYCODE_HOME", "AppSwitch": "KEYCODE_APP_SWITCH",
	"Power": "KEYCODE_POWER", "ContextMenu": "KEYCODE_MENU", "Enter": "KEYCODE_ENTER",
	"Backspace": "KEYCODE_DEL", "Delete": "KEYCODE_FORWARD_DEL", "Tab": "KEYCODE_TAB",
	"Escape": "KEYCODE_ESCAPE", "ArrowUp": "KEYCODE_DPAD_UP", "ArrowDown": "KEYCODE_DPAD_DOWN",
	"ArrowLeft": "KEYCODE_DPAD_LEFT", "ArrowRight": "KEYCODE_DPAD_RIGHT",
	"AudioVolumeUp": "KEYCODE_VOLUME_UP", "AudioVolumeDown": "KEYCODE_VOLUME_DOWN",
}

func (p *phoneScreen) Key(key string) error {
	if code, ok := domKeycodes[key]; ok {
		_, err := adb(p.serial, 5*time.Second, "shell", "input keyevent "+code)
		return err
	}
	if len([]rune(key)) == 1 {
		return p.Text(key)
	}
	return fmt.Errorf("tecla no soportada en el telefono: %s", key)
}

func (p *phoneScreen) Text(s string) error {
	if !isASCII(s) {
		return errors.New("el telefono solo recibe texto sin tildes ni eñes por adb; escribelo sin ellas")
	}
	_, err := adb(p.serial, 10*time.Second, "shell", "input text "+shellQuote(adbText(s)))
	return err
}

// adbText: input text no acepta espacios (van como %s).
func adbText(s string) string { return strings.ReplaceAll(s, " ", "%s") }

func (p *phoneScreen) SetClipboard(string) error {
	return errors.New("el telefono solo recibe texto sin tildes ni eñes por adb (no hay portapapeles); escribelo sin ellas")
}
