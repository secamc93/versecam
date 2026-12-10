package android

// Device: las operaciones sobre un emulador ya arrancado, compartidas por el
// panel (viewer.go) y las herramientas android_* del MCP de versecam.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"math"
	"os"
	"strings"
	"time"
)

type Device struct {
	Inst Instance
	c    screen
}

// screen: pantalla y entrada del dispositivo. El emulador la da por gRPC
// (grpcClient); un telefono, por adb (phoneScreen).
type screen interface {
	Screenshot(format, width, height int) (Frame, error)
	StreamScreenshots(ctx context.Context, format, width, height int, fn func(Frame)) error
	Touch(x, y, id, pressure int) error
	Key(key string) error
	Text(s string) error
	SetClipboard(s string) error
}

func NewDevice(inst Instance) *Device {
	if inst.Phone != "" {
		return &Device{Inst: inst, c: newPhoneScreen(inst.Phone)}
	}
	return &Device{Inst: inst, c: newGRPC(inst.PID, inst.GRPC)}
}

// Ensure arranca (si hace falta) el emulador del worker y espera a que este
// listo. Lo usa el MCP: la primera herramienta android_* tarda lo que tarde
// el arranque.
func Ensure(ws, worker, avd string, timeout time.Duration) (*Device, error) {
	inst, err := Start(ws, worker, avd)
	if err != nil {
		return nil, err
	}
	if err := WaitReady(inst, timeout); err != nil {
		return nil, err
	}
	Touch(ws, worker)
	return NewDevice(inst), nil
}

// ScalePoint lleva un punto de una imagen de iw x ih (lo que ve el usuario)
// a la pantalla del dispositivo dw x dh, recortado a sus bordes.
func ScalePoint(x, y float64, iw, ih, dw, dh int) (int, int) {
	if iw <= 0 || ih <= 0 {
		return clampInt(int(math.Round(x)), 0, dw-1), clampInt(int(math.Round(y)), 0, dh-1)
	}
	sx := x * float64(dw) / float64(iw)
	sy := y * float64(dh) / float64(ih)
	return clampInt(int(math.Round(sx)), 0, dw-1), clampInt(int(math.Round(sy)), 0, dh-1)
}

func clampInt(v, lo, hi int) int {
	if hi < lo {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// FitSize: el tamaño mas grande con la proporcion de dw x dh que cabe en
// maxW x maxH, sin pasar del real.
func FitSize(dw, dh, maxW, maxH int) (int, int) {
	if dw <= 0 || dh <= 0 {
		return 0, 0
	}
	if maxW <= 0 || maxW > dw {
		maxW = dw
	}
	if maxH <= 0 || maxH > dh {
		maxH = dh
	}
	scale := math.Min(float64(maxW)/float64(dw), float64(maxH)/float64(dh))
	w := int(math.Round(float64(dw) * scale))
	h := int(math.Round(float64(dh) * scale))
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	return w, h
}

// Size: resolucion actual de la pantalla (ya rotada) y la rotacion.
func (d *Device) Size() (w, h, rotation int, err error) {
	f, err := d.c.Screenshot(imgPNG, 0, 0)
	if err != nil {
		return 0, 0, 0, err
	}
	return f.Width, f.Height, f.Rotation, nil
}

// rgbToJPEG codifica un cuadro RGB888.
func rgbToJPEG(f Frame, quality int) ([]byte, error) {
	if f.Width <= 0 || f.Height <= 0 || len(f.Data) < f.Width*f.Height*3 {
		return nil, errors.New("cuadro vacio")
	}
	img := image.NewRGBA(image.Rect(0, 0, f.Width, f.Height))
	src, dst := f.Data, img.Pix
	for i, j := 0, 0; i+2 < len(src) && j+3 < len(dst); i, j = i+3, j+4 {
		dst[j], dst[j+1], dst[j+2], dst[j+3] = src[i], src[i+1], src[i+2], 255
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Screenshot: JPEG de la pantalla que cabe en maxW x maxH, mas su tamaño y
// el del dispositivo (para convertir coordenadas).
func (d *Device) Screenshot(maxW, maxH int) (img []byte, w, h, devW, devH int, err error) {
	devW, devH, _, err = d.Size()
	if err != nil {
		return nil, 0, 0, 0, 0, err
	}
	w, h = FitSize(devW, devH, maxW, maxH)
	f, err := d.c.Screenshot(imgRGB888, w, h)
	if err != nil {
		return nil, 0, 0, 0, 0, err
	}
	img, err = rgbToJPEG(f, 80)
	return img, f.Width, f.Height, devW, devH, err
}

// Los toques van por sendTouch (un dedo, id 0): sendMouse llega como
// raton, y en Android 16 el launcher y otras apps no lo toman como toque.
func (d *Device) touch(x, y int, down bool) error {
	pressure := 0
	if down {
		pressure = 1
	}
	return d.c.Touch(x, y, 0, pressure)
}

// Tap: toque corto en coordenadas del dispositivo.
func (d *Device) Tap(x, y int) error {
	if err := d.touch(x, y, true); err != nil {
		return err
	}
	time.Sleep(60 * time.Millisecond)
	return d.touch(x, y, false)
}

// Swipe: arrastre de (x1,y1) a (x2,y2) en ms milisegundos.
func (d *Device) Swipe(x1, y1, x2, y2, ms int) error {
	if ms <= 0 {
		ms = 300
	}
	steps := clampInt(ms/16, 4, 60)
	if err := d.touch(x1, y1, true); err != nil {
		return err
	}
	for k := 1; k <= steps; k++ {
		time.Sleep(time.Duration(ms/steps) * time.Millisecond)
		x := x1 + (x2-x1)*k/steps
		y := y1 + (y2-y1)*k/steps
		if err := d.touch(x, y, true); err != nil {
			return err
		}
	}
	return d.touch(x2, y2, false)
}

// Pointer: dedo apoyado (down) o levantado en x,y, para los arrastres del
// panel (down, move..., up).
func (d *Device) Pointer(x, y int, down bool) error { return d.touch(x, y, down) }

// navKeys: teclas de sistema por nombre amigable -> nombre DOM que entiende
// el gRPC del emulador.
var navKeys = map[string]string{
	"back": "GoBack", "home": "GoHome", "recents": "AppSwitch", "app_switch": "AppSwitch",
	"power": "Power", "menu": "ContextMenu", "enter": "Enter", "backspace": "Backspace",
	"delete": "Delete", "tab": "Tab", "escape": "Escape", "up": "ArrowUp", "down": "ArrowDown",
	"left": "ArrowLeft", "right": "ArrowRight", "volume_up": "AudioVolumeUp", "volume_down": "AudioVolumeDown",
}

// KeyName normaliza una tecla: back/home/recents/enter... o un nombre DOM
// tal cual (Enter, ArrowUp, GoBack).
func KeyName(k string) string {
	if v, ok := navKeys[strings.ToLower(strings.TrimSpace(k))]; ok {
		return v
	}
	return strings.TrimSpace(k)
}

// Key: una tecla (ver KeyName).
func (d *Device) Key(k string) error {
	name := KeyName(k)
	if name == "" {
		return errors.New("tecla vacia")
	}
	return d.c.Key(name)
}

// Text escribe texto en el campo con foco. El gRPC solo traduce ASCII a
// teclas: con tildes, eñes o emojis el texto va por el portapapeles del
// emulador y se pega (KEYCODE_PASTE).
func (d *Device) Text(s string) error {
	if s == "" {
		return nil
	}
	if isASCII(s) {
		return d.c.Text(s)
	}
	if err := d.c.SetClipboard(s); err != nil {
		return err
	}
	time.Sleep(150 * time.Millisecond)
	_, err := adb(d.Inst.Serial(), 5*time.Second, "shell", "input keyevent 279")
	return err
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// UIDump: el arbol de la pantalla (uiautomator) en formato compacto.
func (d *Device) UIDump() (string, error) {
	const path = "/sdcard/versecam_ui.xml"
	out, err := adb(d.Inst.Serial(), 20*time.Second, "exec-out",
		"uiautomator dump "+path+" >/dev/null 2>&1; cat "+path+"; rm -f "+path)
	if err != nil {
		return "", err
	}
	if !strings.Contains(out, "<hierarchy") {
		return "", fmt.Errorf("uiautomator no devolvio el arbol: %s", strings.TrimSpace(out))
	}
	return FormatUIDump([]byte(out))
}

// OpenURL abre una URL (o deep link) con la app que la atienda.
func (d *Device) OpenURL(u string) error {
	u = strings.TrimSpace(u)
	if u == "" {
		return errors.New("url vacia")
	}
	if !strings.Contains(u, "://") && !strings.Contains(u, ":") {
		u = "https://" + u
	}
	out, err := adb(d.Inst.Serial(), 15*time.Second, "shell",
		"am start -a android.intent.action.VIEW -d "+shellQuote(u))
	if err != nil {
		return err
	}
	if strings.Contains(out, "Error") {
		return errors.New(strings.TrimSpace(out))
	}
	return nil
}

// Install instala (o reinstala) un APK del disco.
func (d *Device) Install(path string) (string, error) {
	if _, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("no existe el APK: %s", path)
	}
	out, err := adb(d.Inst.Serial(), 4*time.Minute, "install", "-r", "-t", path)
	out = strings.TrimSpace(out)
	if err != nil {
		return out, err
	}
	if !strings.Contains(out, "Success") {
		return out, errors.New("la instalacion no dijo Success: " + out)
	}
	return out, nil
}

// Rotate gira la pantalla 90 grados (como el boton del emulador).
func (d *Device) Rotate() error {
	if d.Inst.Phone != "" {
		return errors.New("un telefono fisico se gira a mano")
	}
	_, err := adb(d.Inst.Serial(), 5*time.Second, "emu", "rotate")
	return err
}
