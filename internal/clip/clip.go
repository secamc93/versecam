// Package clip lee y escribe el portapapeles del sistema (no el del Chrome
// headless del worktree, que vive aislado): wl-clipboard en Wayland, xclip o
// xsel en X11.
package clip

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"
)

type tool struct{ read, write []string }

func pick() (tool, error) {
	var cands []tool
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		cands = append(cands, tool{[]string{"wl-paste", "--no-newline"}, []string{"wl-copy"}})
	}
	cands = append(cands,
		tool{[]string{"xclip", "-selection", "clipboard", "-o"}, []string{"xclip", "-selection", "clipboard", "-i"}},
		tool{[]string{"xsel", "--clipboard", "--output"}, []string{"xsel", "--clipboard", "--input"}},
	)
	for _, t := range cands {
		if _, err := exec.LookPath(t.read[0]); err == nil {
			return t, nil
		}
	}
	return tool{}, errors.New("no hay wl-clipboard, xclip ni xsel para usar el portapapeles")
}

// Read devuelve el texto del portapapeles ("" si esta vacio o no es texto).
func Read() (string, error) {
	t, err := pick()
	if err != nil {
		return "", err
	}
	cmd := exec.Command(t.read[0], t.read[1:]...)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := runTimeout(cmd, 3*time.Second); err != nil {
		// xclip sale con error cuando el portapapeles no tiene texto.
		return "", nil
	}
	return out.String(), nil
}

// Write deja text en el portapapeles. xclip/wl-copy quedan vivos en segundo
// plano como duenos de la seleccion; por eso no se espera a que terminen.
func Write(text string) error {
	t, err := pick()
	if err != nil {
		return err
	}
	cmd := exec.Command(t.write[0], t.write[1:]...)
	cmd.Stdin = strings.NewReader(text)
	cmd.Stdout, cmd.Stderr = nil, nil
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func runTimeout(cmd *exec.Cmd, d time.Duration) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-time.After(d):
		_ = cmd.Process.Kill()
		return errors.New("el portapapeles no respondio")
	}
}
