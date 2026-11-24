// Package android: un emulador de Android por worktree, pintado en el panel
// Android de versecam (al lado de la terminal y del navegador) y manejado
// por el agente con las herramientas android_* del MCP de versecam.
//
// Igual que el navegador (internal/browser), el emulador es perezoso: arranca
// cuando se abre el panel o cuando la IA usa una herramienta android_*, y se
// apaga al cerrar el panel, al pulsar «apagar» o si nadie lo usa en un rato
// (ver Reap). Corre sin ventana (-no-window) y con -read-only, asi varios
// worktrees pueden levantar el mismo AVD a la vez sin pisarse.
//
// Imagen e input van por el gRPC del emulador (grpc.go, sin stubs
// generados); lo que no tiene gRPC (uiautomator, instalar, abrir URL,
// rotar) va por adb.
package android

import (
	"errors"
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
// orden alfabetico.
func AVDs() []string {
	matches, _ := filepath.Glob(filepath.Join(avdHome(), "*.ini"))
	out := []string{}
	for _, m := range matches {
		out = append(out, strings.TrimSuffix(filepath.Base(m), ".ini"))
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
