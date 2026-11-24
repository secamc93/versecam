package android

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// adb corre `adb -s <serial> args...` con tiempo limite y devuelve stdout.
func adb(serial string, timeout time.Duration, args ...string) (string, error) {
	return runADB(timeout, append([]string{"-s", serial}, args...)...)
}

// adbGlobal: un comando de adb sin dispositivo (devices, kill-server...).
func adbGlobal(timeout time.Duration, args ...string) (string, error) {
	return runADB(timeout, args...)
}

func runADB(timeout time.Duration, full ...string) (string, error) {
	bin, err := adbBin()
	if err != nil {
		return "", err
	}
	args := full
	if len(args) > 2 && args[0] == "-s" {
		args = args[2:]
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, full...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = strings.TrimSpace(out.String())
		}
		if ctx.Err() != nil {
			return out.String(), fmt.Errorf("adb %s: tiempo agotado", args[0])
		}
		return out.String(), fmt.Errorf("adb %s: %v %s", args[0], err, msg)
	}
	return out.String(), nil
}

// shellQuote: un argumento para el sh del dispositivo, entre comillas
// simples (adb shell junta los argumentos y los vuelve a partir alla).
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
