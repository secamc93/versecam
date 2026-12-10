package android

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"time"
)

// Viewer es el panel Android de un worker: arranca el emulador al abrirse,
// sigue la pantalla por streamScreenshot (un cuadro cada vez que cambia,
// codificado en JPEG) y le reenvia los toques y teclas del usuario.
type Viewer struct {
	ws, worker string

	mu       sync.Mutex
	inst     Instance
	dev      *Device
	status   string // off, booting, ready, error
	errMsg   string
	frame    []byte
	seq      int64
	fw, fh   int // tamaño del ultimo cuadro
	devW     int // pantalla del dispositivo (ya rotada)
	devH     int
	rotation int
	wantW    int // tamaño del panel (px reales)
	wantH    int
	streamW  int
	streamH  int
	cancel   context.CancelFunc
	booting  bool
	lastSeen time.Time
	stopped  time.Time // un estado que llegue tarde no lo vuelve a encender
	downAt   time.Time // ultimo "down" del panel
}

// minPress: lo minimo que dura un toque del panel.
const minPress = 60 * time.Millisecond

var (
	viewersMu sync.Mutex
	viewers   = map[string]*Viewer{}
)

// Get devuelve el visor del worker, arrancando el emulador si hace falta
// (sin esperar: el estado dice "booting" hasta que termine).
func Get(ws, worker, avd string) (*Viewer, error) {
	key := ws + "/" + worker
	viewersMu.Lock()
	v := viewers[key]
	if v == nil {
		v = &Viewer{ws: ws, worker: worker, status: "off"}
		viewers[key] = v
	}
	viewersMu.Unlock()
	if err := v.ensure(avd); err != nil {
		return nil, err
	}
	return v, nil
}

// Lookup devuelve el visor si existe (sin arrancar nada).
func Lookup(ws, worker string) *Viewer {
	viewersMu.Lock()
	defer viewersMu.Unlock()
	return viewers[ws+"/"+worker]
}

func (v *Viewer) ensure(avd string) error {
	v.mu.Lock()
	v.lastSeen = time.Now()
	if time.Since(v.stopped) < 5*time.Second {
		v.mu.Unlock()
		return errors.New("el emulador se acaba de apagar")
	}
	if v.dev != nil && v.inst.alive() && v.sameTarget() {
		v.mu.Unlock()
		return nil
	}
	if v.booting {
		v.mu.Unlock()
		return nil
	}
	v.resetLocked()
	v.booting = true
	v.status = "booting"
	v.errMsg = ""
	v.mu.Unlock()

	inst, err := Start(v.ws, v.worker, avd)
	if err != nil {
		v.mu.Lock()
		v.booting, v.status, v.errMsg = false, "error", err.Error()
		v.mu.Unlock()
		return err
	}
	v.mu.Lock()
	v.inst = inst
	v.mu.Unlock()
	go v.boot(inst)
	return nil
}

// boot espera el arranque y abre el stream de la pantalla.
func (v *Viewer) boot(inst Instance) {
	err := WaitReady(inst, 4*time.Minute)
	v.mu.Lock()
	defer v.mu.Unlock()
	v.booting = false
	if v.inst.PID != inst.PID {
		return // se apago (o cambio) mientras arrancaba
	}
	if err != nil {
		v.status, v.errMsg = "error", err.Error()
		return
	}
	v.dev = NewDevice(inst)
	v.status = "ready"
	v.restartStreamLocked()
}

// resetLocked olvida el emulador anterior (se apago o murio).
func (v *Viewer) resetLocked() {
	if v.cancel != nil {
		v.cancel()
		v.cancel = nil
	}
	v.dev = nil
	v.devW, v.devH, v.streamW, v.streamH = 0, 0, 0, 0
}

// restartStreamLocked (re)abre el stream al tamaño del panel.
func (v *Viewer) restartStreamLocked() {
	if v.dev == nil {
		return
	}
	if v.cancel != nil {
		v.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	v.cancel = cancel
	dev := v.dev
	go v.stream(ctx, dev)
}

func (v *Viewer) stream(ctx context.Context, dev *Device) {
	for ctx.Err() == nil {
		w, h, rot, err := dev.Size()
		if err != nil {
			if !dev.Inst.alive() {
				v.mu.Lock()
				if v.dev == dev {
					v.resetLocked()
					v.status, v.errMsg = "off", "el emulador se cerro"
				}
				v.mu.Unlock()
				return
			}
			sleepCtx(ctx, time.Second)
			continue
		}
		v.mu.Lock()
		v.devW, v.devH, v.rotation = w, h, rot
		maxW, maxH := v.wantW, v.wantH
		v.mu.Unlock()
		if maxW < 200 || maxH < 200 {
			maxW, maxH = 720, 1280
		}
		sw, sh := FitSize(w, h, maxW, maxH)
		v.mu.Lock()
		v.streamW, v.streamH = sw, sh
		v.mu.Unlock()
		err = dev.c.StreamScreenshots(ctx, imgRGB888, sw, sh, func(f Frame) {
			img, err := rgbToJPEG(f, 75)
			if err != nil {
				return
			}
			v.mu.Lock()
			v.frame, v.fw, v.fh = img, f.Width, f.Height
			v.seq++
			rotChanged := f.Rotation != v.rotation
			v.mu.Unlock()
			if rotChanged {
				// Giro: se vuelve a medir la pantalla y a pedir el tamaño.
				go func() {
					v.mu.Lock()
					v.restartStreamLocked()
					v.mu.Unlock()
				}()
			}
		})
		if ctx.Err() != nil {
			return
		}
		_ = err // se corto el stream: se reintenta
		sleepCtx(ctx, 500*time.Millisecond)
	}
}

func sleepCtx(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// State: lo que pinta el panel.
type State struct {
	Status   string `json:"status"` // off, booting, ready, error
	Error    string `json:"error,omitempty"`
	AVD      string `json:"avd,omitempty"`
	Serial   string `json:"serial,omitempty"`
	Seq      int64  `json:"seq"`
	Width    int    `json:"width"`  // ultimo cuadro
	Height   int    `json:"height"` //
	DevW     int    `json:"dev_w"`  // pantalla del dispositivo
	DevH     int    `json:"dev_h"`
	Rotation int    `json:"rotation"`
}

// Sync recibe el tamaño del panel (px reales) y devuelve el estado. Si el
// panel cambio bastante de tamaño, pide cuadros del nuevo tamaño.
func (v *Viewer) Sync(width, height int) State {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.lastSeen = time.Now()
	Touch(v.ws, v.worker)
	if v.status == "ready" && !v.inst.alive() {
		v.resetLocked()
		v.status, v.errMsg = "off", "el emulador se cerro"
	}
	if width >= 200 && height >= 200 {
		v.wantW, v.wantH = width, height
		if v.status == "ready" && v.devW > 0 {
			sw, sh := FitSize(v.devW, v.devH, width, height)
			if absInt(sw-v.streamW) > 48 || absInt(sh-v.streamH) > 48 {
				v.restartStreamLocked()
			}
		}
	}
	st := State{Status: v.status, Error: v.errMsg, Seq: v.seq, Width: v.fw, Height: v.fh,
		DevW: v.devW, DevH: v.devH, Rotation: v.rotation}
	if v.inst.Active() {
		st.AVD, st.Serial = v.inst.AVD, v.inst.Serial()
	}
	return st
}

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// Frame devuelve el ultimo cuadro JPEG y su numero.
func (v *Viewer) Frame() ([]byte, int64) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.lastSeen = time.Now()
	return v.frame, v.seq
}

// Input aplica una accion del panel. Las coordenadas vienen en pixeles del
// cuadro que se ve (iw x ih) y se escalan a la pantalla del dispositivo.
func (v *Viewer) Input(kind string, args map[string]string) error {
	v.mu.Lock()
	dev := v.dev
	devW, devH := v.devW, v.devH
	v.mu.Unlock()
	if dev == nil {
		return errors.New("el emulador todavia no esta listo")
	}
	if devW <= 0 || devH <= 0 {
		return errors.New("el emulador todavia no mostro su pantalla")
	}
	num := func(k string) float64 {
		f, _ := strconv.ParseFloat(args[k], 64)
		return f
	}
	point := func() (int, int) {
		return ScalePoint(num("x"), num("y"), int(num("iw")), int(num("ih")), devW, devH)
	}
	switch kind {
	case "down", "move":
		x, y := point()
		if kind == "down" {
			v.mu.Lock()
			v.downAt = time.Now()
			v.mu.Unlock()
		}
		return dev.Pointer(x, y, true)
	case "up":
		// Un toque de menos de ~50 ms (clic rapido) Android lo descarta: se
		// alarga lo que falte.
		v.mu.Lock()
		held := time.Since(v.downAt)
		v.mu.Unlock()
		if held < minPress {
			time.Sleep(minPress - held)
		}
		x, y := point()
		return dev.Pointer(x, y, false)
	case "tap":
		x, y := point()
		return dev.Tap(x, y)
	case "wheel":
		// La rueda se vuelve un arrastre corto: rueda abajo = dedo hacia arriba.
		x, y := point()
		dy := num("dy") * float64(devH) / maxF(num("ih"), 1)
		dist := clampInt(int(dy*1.5), -devH*2/5, devH*2/5)
		if dist == 0 {
			return nil
		}
		y2 := clampInt(y-dist, 0, devH-1)
		go func() { _ = dev.Swipe(x, y, x, y2, 120) }()
		return nil
	case "key":
		return dev.Key(args["key"])
	case "text":
		return dev.Text(args["s"])
	case "back", "home", "recents":
		return dev.Key(kind)
	case "rotate":
		return dev.Rotate()
	}
	return errors.New("accion desconocida: " + kind)
}

func maxF(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

// Stop apaga el emulador del panel.
func (v *Viewer) Stop() error {
	v.mu.Lock()
	v.resetLocked()
	v.status, v.errMsg, v.frame, v.seq = "off", "", nil, 0
	v.stopped = time.Now()
	v.inst = Instance{}
	v.mu.Unlock()
	return Stop(v.ws, v.worker)
}

// sameTarget: el worktree sigue apuntando al mismo dispositivo. Otro proceso
// (el MCP del agente) puede atar o soltar un telefono mientras el panel
// mira: entonces el visor se reinicia contra lo que toque ahora.
func (v *Viewer) sameTarget() bool {
	phone, attached := AttachedPhone(v.ws, v.worker)
	if v.inst.Phone == "" {
		return !attached
	}
	return attached && phone.Phone == v.inst.Phone
}
