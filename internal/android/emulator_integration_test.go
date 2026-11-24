//go:build emulator

package android

// Prueba real contra un emulador (requiere SDK, un AVD y KVM):
//
//	go test -tags emulator -run TestEmulatorReal -v -timeout 10m ./internal/android/
//
// VERSECAM_TEST_AVD elige el AVD (por defecto el primero). Arranca un
// emulador -read-only con Start, espera el arranque, toma un cuadro, manda
// toques, teclas y texto, lee el arbol de uiautomator y lo apaga con Stop.

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestEmulatorReal(t *testing.T) {
	ws, worker := "versecam-test", "emu-"+time.Now().Format("150405")
	inst, err := Start(ws, worker, os.Getenv("VERSECAM_TEST_AVD"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := Stop(ws, worker); err != nil {
			t.Errorf("Stop: %v", err)
		}
		if inst.Alive() {
			t.Errorf("el emulador %s sigue vivo tras Stop", inst.Serial())
		}
		_ = os.RemoveAll(Dir(ws, worker))
	}()
	t.Logf("emulador %s (%s) pid %d gRPC %d", inst.Serial(), inst.AVD, inst.PID, inst.GRPC)

	// Un segundo Start del mismo worker devuelve el mismo emulador.
	again, err := Start(ws, worker, "")
	if err != nil || again.PID != inst.PID {
		t.Fatalf("Start repetido debia devolver el mismo emulador: %+v %v", again, err)
	}

	t0 := time.Now()
	if err := WaitReady(inst, 4*time.Minute); err != nil {
		t.Fatal(err)
	}
	t.Logf("listo en %s", time.Since(t0).Round(time.Millisecond))
	dev := NewDevice(inst)

	if err := dev.Key("home"); err != nil {
		t.Fatalf("home: %v", err)
	}
	time.Sleep(1500 * time.Millisecond)
	img, w, h, dw, dh, err := dev.Screenshot(540, 0)
	if err != nil || len(img) < 1000 {
		t.Fatalf("captura: %v (%d bytes)", err, len(img))
	}
	t.Logf("captura %dx%d de %dx%d, %d bytes", w, h, dw, dh, len(img))
	if out := os.Getenv("VERSECAM_TEST_SHOT"); out != "" {
		_ = os.WriteFile(out, img, 0o644)
	}

	dump, err := dev.UIDump()
	if err != nil {
		t.Fatalf("ui dump: %v", err)
	}
	t.Logf("ui dump: %d lineas", strings.Count(dump, "\n"))

	// Stream: al menos un cuadro.
	v := &Viewer{ws: ws, worker: worker, status: "ready", inst: inst, dev: dev, wantW: 540, wantH: 1200}
	v.mu.Lock()
	v.restartStreamLocked()
	v.mu.Unlock()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, seq := v.Frame(); seq > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	frame, seq := v.Frame()
	if seq == 0 || len(frame) == 0 {
		t.Fatal("el stream no entrego cuadros")
	}
	st := v.Sync(540, 1200)
	t.Logf("stream: cuadro %d %dx%d (%d bytes)", st.Seq, st.Width, st.Height, len(frame))

	// Input del panel: toque en el centro (coordenadas del cuadro) y abrir
	// recientes / volver.
	if err := v.Input("tap", map[string]string{"x": "270", "y": "600", "iw": "540", "ih": "1200"}); err != nil {
		t.Fatalf("tap: %v", err)
	}
	if err := v.Input("recents", nil); err != nil {
		t.Fatalf("recents: %v", err)
	}
	time.Sleep(800 * time.Millisecond)
	if err := v.Input("home", nil); err != nil {
		t.Fatalf("home: %v", err)
	}
	if err := dev.Swipe(dw/2, dh*3/4, dw/2, dh/4, 250); err != nil {
		t.Fatalf("swipe: %v", err)
	}
	if err := dev.Key("home"); err != nil {
		t.Fatal(err)
	}
	v.mu.Lock()
	v.resetLocked()
	v.mu.Unlock()
}
