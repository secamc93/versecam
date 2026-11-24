// Package android: un emulador de Android por worktree, pintado en el panel
// Android de versecam (al lado de la terminal y del navegador) y manejado
// por el agente con las herramientas android_* del MCP de versecam.
//
// Igual que el navegador (internal/browser), el emulador es perezoso: arranca
// cuando se abre el panel o cuando la IA usa una herramienta android_*, y se
// apaga al pulsar «apagar» o si nadie lo usa en un rato (ver Reap); cerrar el
// panel solo lo oculta. Cada worktree tiene su propio AVD, clonado del base la
// primera vez (ver WorkerAVD): lo instalado y la sesion de la app sobreviven
// a los reinicios, como el perfil del navegador del worktree.
//
// Imagen e input van por el gRPC del emulador (grpc.go, sin stubs
// generados); lo que no tiene gRPC (uiautomator, instalar, abrir URL,
// rotar) va por adb.
package android

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// SDKRoot: $ANDROID_HOME, $ANDROID_SDK_ROOT o ~/Android/Sdk.
func SDKRoot() string {
	for _, env := range []string{"ANDROID_HOME", "ANDROID_SDK_ROOT"} {
		if v := os.Getenv(env); v != "" {
			if st, err := os.Stat(v); err == nil && st.IsDir() {
				return v
			}
		}
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Android", "Sdk")
}

func sdkTool(rel, name string) (string, error) {
	p := filepath.Join(SDKRoot(), rel)
	if st, err := os.Stat(p); err == nil && !st.IsDir() {
		return p, nil
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	return "", errors.New("no se encontro " + name + " (instala el SDK de Android en ~/Android/Sdk o define ANDROID_HOME)")
}

func emulatorBin() (string, error) { return sdkTool(filepath.Join("emulator", "emulator"), "emulator") }
func adbBin() (string, error)      { return sdkTool(filepath.Join("platform-tools", "adb"), "adb") }

// avdHome: $ANDROID_AVD_HOME o ~/.android/avd.
func avdHome() string {
	if v := os.Getenv("ANDROID_AVD_HOME"); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".android", "avd")
}

// AVDs lista los AVD instalados (los <nombre>.ini de ~/.android/avd), en
// orden alfabetico. Los clones de worktree (prefijo vc-) no son AVD base.
func AVDs() []string {
	matches, _ := filepath.Glob(filepath.Join(avdHome(), "*.ini"))
	out := []string{}
	for _, m := range matches {
		name := strings.TrimSuffix(filepath.Base(m), ".ini")
		if strings.HasPrefix(name, workerAVDPrefix) {
			continue
		}
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// PickAVD: el pedido (config android_avd) si existe; si no, el primero.
func PickAVD(want string, avail []string) (string, error) {
	if len(avail) == 0 {
		return "", errors.New("no hay AVDs: crea uno con Android Studio (Device Manager) o avdmanager")
	}
	if want == "" {
		return avail[0], nil
	}
	for _, a := range avail {
		if a == want {
			return a, nil
		}
	}
	return "", errors.New("el AVD " + want + " (android_avd en la config) no existe; hay: " + strings.Join(avail, ", "))
}

// workerAVDPrefix marca los AVD que versecam clona para un worktree.
const workerAVDPrefix = "vc-"

// WorkerAVDName: el AVD propio del worktree, derivado del base. Solo letras,
// numeros, punto, guion y guion bajo (lo que acepta el emulador).
func WorkerAVDName(base, ws, worker string) string {
	clean := func(s string) string {
		return strings.Map(func(r rune) rune {
			switch {
			case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
				return r
			}
			return '_'
		}, s)
	}
	return workerAVDPrefix + clean(base) + "-" + clean(ws) + "-" + clean(worker)
}

// WorkerAVD devuelve el AVD propio del worktree y lo crea si no existe:
// copia el config.ini del base (sin datos ni snapshots) y apunta a la misma
// imagen del sistema. El primer arranque es en frio y crea su userdata; los
// siguientes conservan lo que haya en el (apps, sesiones), como el perfil del
// navegador de ese worktree.
func WorkerAVD(base, ws, worker string) (string, error) {
	name := WorkerAVDName(base, ws, worker)
	home := avdHome()
	dir := filepath.Join(home, name+".avd")
	ini := filepath.Join(home, name+".ini")
	if _, err := os.Stat(filepath.Join(dir, "config.ini")); err == nil {
		if _, err := os.Stat(ini); err == nil {
			return name, nil
		}
	}
	baseIni, err := readIni(filepath.Join(home, base+".ini"))
	if err != nil {
		return "", fmt.Errorf("no se pudo leer el AVD base %s: %w", base, err)
	}
	baseDir := baseIni["path"]
	if baseDir == "" {
		baseDir = filepath.Join(home, base+".avd")
	}
	cfg, err := os.ReadFile(filepath.Join(baseDir, "config.ini"))
	if err != nil {
		return "", fmt.Errorf("no se pudo leer el config.ini de %s: %w", base, err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "config.ini"), workerConfig(cfg, name), 0o644); err != nil {
		return "", err
	}
	target := baseIni["target"]
	body := "avd.ini.encoding=UTF-8\npath=" + dir + "\npath.rel=avd/" + name + ".avd\n"
	if target != "" {
		body += "target=" + target + "\n"
	}
	if err := os.WriteFile(ini, []byte(body), 0o644); err != nil {
		return "", err
	}
	return name, nil
}

// workerConfig: el config.ini del base con el nombre del clon y sin las
// rutas de datos que el base tenga fijadas (el clon crea las suyas).
func workerConfig(cfg []byte, name string) []byte {
	var out []string
	for _, line := range strings.Split(string(cfg), "\n") {
		key := strings.TrimSpace(strings.SplitN(line, "=", 2)[0])
		switch key {
		case "AvdId", "avd.ini.displayname", "disk.dataPartition.path":
			continue
		}
		out = append(out, line)
	}
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	out = append(out, "AvdId = "+name, "avd.ini.displayname = "+name, "")
	return []byte(strings.Join(out, "\n"))
}

func readIni(path string) (map[string]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	vals := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		parts := strings.SplitN(line, "=", 2)
		if len(parts) == 2 {
			vals[strings.TrimSpace(parts[0])] = strings.TrimSpace(parts[1])
		}
	}
	return vals, nil
}
