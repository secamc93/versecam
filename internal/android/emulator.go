package android

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Instance es un emulador lanzado por versecam para un worktree. Se guarda
// en ~/.cache/versecam/android/<ws>/<worker>/instance.json: el panel (app) y
// el MCP del agente (otro proceso) encuentran asi el mismo emulador.
type Instance struct {
	AVD     string    `json:"avd"`
	Console int       `json:"console"`
	GRPC    int       `json:"grpc"`
	PID     int       `json:"pid"`
	Started time.Time `json:"started"`
	// Phone: serial de adb de un telefono fisico atado al worktree en vez
	// del emulador (ver phone.go). Con Phone, AVD es el modelo y los puertos
	// y el PID van en cero.
	Phone string `json:"phone,omitempty"`
}

// Serial de adb del emulador (o del telefono atado).
func (i Instance) Serial() string {
	if i.Phone != "" {
		return i.Phone
	}
	return "emulator-" + strconv.Itoa(i.Console)
}

// Active: hay un emulador lanzado o un telefono atado (responda o no).
func (i Instance) Active() bool { return i.PID > 0 || i.Phone != "" }

func cacheBase() string {
	base, err := os.UserCacheDir()
	if err != nil {
		base = os.TempDir()
	}
	return filepath.Join(base, "versecam", "android")
}

// Dir es la carpeta del emulador del worker (estado, log y lock).
func Dir(ws, worker string) string {
	return filepath.Join(cacheBase(), safe(ws), safe(worker))
}

func safe(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == 0 {
			return '_'
		}
		return r
	}, s)
}

func statePath(ws, worker string) string { return filepath.Join(Dir(ws, worker), "instance.json") }

// Alive: el emulador sigue corriendo.
func (i Instance) Alive() bool { return i.alive() }

// alive: el proceso existe y es un emulador con esa consola (no un pid
// reciclado por otro programa).
func (i Instance) alive() bool {
	if i.Phone != "" {
		return phoneState(i.Phone) == "device"
	}
	if i.PID <= 0 {
		return false
	}
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", i.PID))
	if err != nil {
		return false
	}
	return cmdlineHasPort(raw, i.Console)
}

// cmdlineHasPort: /proc/<pid>/cmdline (argumentos separados por \0) trae
// "-port <consola>".
func cmdlineHasPort(cmdline []byte, console int) bool {
	args := bytes.Split(bytes.TrimRight(cmdline, "\x00"), []byte{0})
	for k := 0; k+1 < len(args); k++ {
		if string(args[k]) == "-port" && string(args[k+1]) == strconv.Itoa(console) {
			return true
		}
	}
	return false
}

// Load devuelve el emulador del worker si esta corriendo. Si quedo un estado
// viejo (el emulador murio), lo borra.
func Load(ws, worker string) (Instance, bool) {
	return loadPath(statePath(ws, worker))
}

func loadPath(path string) (Instance, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Instance{}, false
	}
	var inst Instance
	if json.Unmarshal(raw, &inst) != nil {
		_ = os.Remove(path)
		return Instance{}, false
	}
	if !inst.alive() {
		// Un telefono que no responde sigue atado (se cayo el Wi-Fi o se
		// apago la pantalla); solo un emulador muerto deja estado viejo.
		if inst.Phone == "" {
			_ = os.Remove(path)
		}
		return Instance{}, false
	}
	return inst, true
}

// Touch marca el emulador como usado ahora (lo miran el panel y el MCP); el
// recolector (Reap) apaga los que llevan rato sin uso.
func Touch(ws, worker string) {
	now := time.Now()
	_ = os.Chtimes(statePath(ws, worker), now, now)
}

// withLock corre fn con un flock exclusivo sobre path (entre procesos: la
// app y los MCP de los agentes).
func withLock(path string, fn func() error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return fn()
}

// reservedPorts: los puertos de los emuladores de versecam ya lanzados (en
// cualquier worker), aunque todavia no esten escuchando.
func reservedPorts() map[int]bool {
	out := map[int]bool{}
	matches, _ := filepath.Glob(filepath.Join(cacheBase(), "*", "*", "instance.json"))
	for _, m := range matches {
		if inst, ok := loadPath(m); ok {
			out[inst.Console], out[inst.Console+1], out[inst.GRPC] = true, true, true
		}
	}
	return out
}

// Start lanza el emulador del worker si no esta corriendo y vuelve enseguida
// (el arranque sigue en segundo plano; ver WaitReady). avd vacio = el de la
// config o el primero instalado.
func Start(ws, worker, avd string) (Instance, error) {
	var inst Instance
	err := withLock(filepath.Join(Dir(ws, worker), "lock"), func() error {
		if cur, ok := Load(ws, worker); ok {
			inst = cur
			return nil
		}
		if phone, ok := AttachedPhone(ws, worker); ok {
			if reconnectPhone(phone) {
				inst = phone
				return nil
			}
			return fmt.Errorf("el telefono %s no responde: revisa que siga en la misma red con la depuracion inalambrica activa y conectalo de nuevo (android_connect), o sueltalo (android_disconnect) para usar el emulador", phone.Phone)
		}
		bin, err := emulatorBin()
		if err != nil {
			return err
		}
		base, err := PickAVD(avd, AVDs())
		if err != nil {
			return err
		}
		name, err := WorkerAVD(base, ws, worker)
		if err != nil {
			return err
		}
		// El reparto de puertos va con un lock global: dos workers que abren
		// su panel a la vez no eligen el mismo par.
		return withLock(filepath.Join(cacheBase(), "ports.lock"), func() error {
			reserved := reservedPorts()
			busy := func(p int) bool { return reserved[p] || portBusy(p) }
			console, err := pickConsolePort(busy)
			if err != nil {
				return err
			}
			grpc, err := pickGRPCPort(console, busy)
			if err != nil {
				return err
			}
			dir := Dir(ws, worker)
			logf, err := os.OpenFile(filepath.Join(dir, "emulator.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if err != nil {
				return err
			}
			defer logf.Close()
			cmd := exec.Command(bin, emulatorArgs(name, console, grpc)...)
			cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, logf, logf
			// Desacoplado (setsid): sobrevive a quien lo lanzo, sea el panel
			// o el MCP del agente; se apaga con Stop o con Reap.
			cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			if err := cmd.Start(); err != nil {
				return err
			}
			go func() { _ = cmd.Wait() }() // sin zombis mientras este proceso viva
			inst = Instance{AVD: name, Console: console, GRPC: grpc, PID: cmd.Process.Pid, Started: time.Now()}
			raw, _ := json.MarshalIndent(inst, "", "  ")
			return os.WriteFile(statePath(ws, worker), raw, 0o600)
		})
	})
	return inst, err
}

// emulatorArgs: sin ventana ni audio y gRPC con el token de la consola. Sin
// -read-only: el AVD es del worktree (WorkerAVD), asi que guarda sus datos.
func emulatorArgs(avd string, console, grpc int) []string {
	return []string{
		"-avd", avd,
		"-no-window", "-no-audio", "-no-boot-anim", "-no-metrics",
		"-port", strconv.Itoa(console),
		"-grpc", strconv.Itoa(grpc), "-grpc-use-token",
	}
}

// Booted: el sistema termino de arrancar (gRPC getStatus).
func (i Instance) Booted() bool {
	if i.Phone != "" {
		return i.alive()
	}
	ok, err := newGRPC(i.PID, i.GRPC).Booted()
	return err == nil && ok
}

// WaitReady espera a que el emulador termine de arrancar y adb lo vea.
func WaitReady(inst Instance, timeout time.Duration) error {
	if inst.Phone != "" {
		if !inst.alive() {
			return fmt.Errorf("el telefono %s no responde", inst.Phone)
		}
		return nil
	}
	deadline := time.Now().Add(timeout)
	c := newGRPC(inst.PID, inst.GRPC)
	for {
		if !inst.alive() {
			return errors.New("el emulador se cerro al arrancar (ver emulator.log)")
		}
		if ok, err := c.Booted(); err == nil && ok {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("el emulador %s no termino de arrancar en %s", inst.AVD, timeout)
		}
		time.Sleep(700 * time.Millisecond)
	}
	left := time.Until(deadline)
	if left < 10*time.Second {
		left = 10 * time.Second
	}
	if _, err := adb(inst.Serial(), left, "wait-for-device"); err != nil {
		return fmt.Errorf("adb no ve %s: %w", inst.Serial(), err)
	}
	// gRPC dice "booted" un poco antes de que Android termine de arrancar
	// (y el launcher ignore los toques): se espera sys.boot_completed.
	for {
		out, _ := adb(inst.Serial(), 5*time.Second, "shell", "getprop sys.boot_completed")
		if strings.TrimSpace(out) == "1" {
			waitFocus(inst.Serial(), 30*time.Second)
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("el emulador %s no termino de arrancar en %s", inst.AVD, timeout)
		}
		time.Sleep(700 * time.Millisecond)
	}
}

// waitFocus: tras sys.boot_completed el sistema todavia tarda unos segundos
// en asentarse (en Android 16 el launcher se vuelve a crear ~5 s despues) y
// los toques de ese rato se pierden. Se espera a que la ventana con el foco
// sea la de una app y no cambie durante focusStable (sin pasar de max: no es
// un error, solo una espera).
func waitFocus(serial string, max time.Duration) {
	deadline := time.Now().Add(max)
	last, since := "", time.Now()
	for time.Now().Before(deadline) {
		out, _ := adb(serial, 5*time.Second, "shell", "dumpsys window | grep -m1 mCurrentFocus")
		line := strings.TrimSpace(out)
		if line != last {
			last, since = line, time.Now()
		} else if focusReady(line) && time.Since(since) >= focusStable {
			return
		}
		time.Sleep(700 * time.Millisecond)
	}
}

const focusStable = 6 * time.Second

// focusReady: la linea mCurrentFocus de dumpsys window nombra una ventana
// de una app (no null ni la de arranque).
func focusReady(line string) bool {
	line = strings.TrimSpace(line)
	return strings.Contains(line, "mCurrentFocus=Window{") && !strings.Contains(line, "Splash") &&
		!strings.Contains(line, "NotificationShade")
}

// Stop apaga el emulador del worker (adb emu kill y, si no responde, señal
// al grupo de procesos) y borra su estado.
func Stop(ws, worker string) error {
	if _, ok := AttachedPhone(ws, worker); ok {
		_, err := DetachPhone(ws, worker)
		return err
	}
	inst, ok := Load(ws, worker)
	if !ok {
		return nil // ya estaba apagado
	}
	err := stopInstance(inst)
	if err == nil {
		_ = os.Remove(statePath(ws, worker))
	}
	return err
}

func stopInstance(inst Instance) error {
	if inst.Phone != "" {
		return nil // un telefono no se apaga: Stop solo lo suelta
	}
	_, _ = adb(inst.Serial(), 5*time.Second, "emu", "kill")
	if waitGone(inst, 15*time.Second) {
		waitADBForget(inst.Serial(), 5*time.Second)
		return nil
	}
	// Solo se manda señal si el pid sigue siendo el emulador (no uno
	// reciclado): al grupo, porque corre con setsid.
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		if !inst.alive() {
			break
		}
		_ = syscall.Kill(-inst.PID, sig)
		if waitGone(inst, 5*time.Second) {
			return nil
		}
	}
	if inst.alive() {
		return fmt.Errorf("no se pudo apagar el emulador (pid %d)", inst.PID)
	}
	waitADBForget(inst.Serial(), 5*time.Second)
	return nil
}

// waitADBForget: el servidor de adb tarda un momento en sacar de su lista al
// emulador apagado (queda "offline"); se espera a que lo olvide.
func waitADBForget(serial string, d time.Duration) {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		out, err := adbGlobal(3*time.Second, "devices")
		if err != nil || !strings.Contains(out, serial+"\t") {
			return
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// waitGone espera a que el emulador termine: primero deja de ser el emulador
// (al cerrarse, /proc/<pid>/cmdline queda vacio) y luego el proceso
// desaparece del todo (asi adb ya no lo lista al volver).
func waitGone(inst Instance, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) && inst.alive() {
		time.Sleep(200 * time.Millisecond)
	}
	if inst.alive() {
		return false
	}
	exitDeadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(exitDeadline) && syscall.Kill(inst.PID, 0) == nil {
		time.Sleep(200 * time.Millisecond)
	}
	return true
}

// Reap apaga los emuladores de versecam (de cualquier workspace) que nadie
// usa hace mas de idle: ni el panel ni el agente los tocaron (Touch). Es la
// red de seguridad para no dejar emuladores huerfanos si la app se cerro con
// el panel abierto.
func Reap(idle time.Duration) []string {
	var stopped []string
	matches, _ := filepath.Glob(filepath.Join(cacheBase(), "*", "*", "instance.json"))
	for _, m := range matches {
		st, err := os.Stat(m)
		if err != nil || time.Since(st.ModTime()) < idle {
			continue
		}
		if raw, ok := rawState(m); ok && raw.Phone != "" {
			continue // un telefono atado no se suelta por inactividad
		}
		inst, ok := loadPath(m)
		if !ok {
			continue
		}
		if stopInstance(inst) == nil {
			_ = os.Remove(m)
			stopped = append(stopped, inst.Serial())
		}
	}
	return stopped
}
