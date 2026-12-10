//go:build emulator

package android

// La via de telefono (phoneScreen: screencap + input por adb) contra un
// emulador real, que para adb es un dispositivo mas:
//
//	go test -tags emulator -run TestPhoneScreenReal -v -timeout 10m ./internal/android/

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPhoneScreenReal(t *testing.T) {
	ws, worker := "versecam-test", "phone-"+time.Now().Format("150405")
	inst, err := Start(ws, worker, os.Getenv("VERSECAM_TEST_AVD"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = Stop(ws, worker)
		_ = os.RemoveAll(Dir(ws, worker))
		home := avdHome()
		_ = os.RemoveAll(filepath.Join(home, inst.AVD+".avd"))
		_ = os.Remove(filepath.Join(home, inst.AVD+".ini"))
	}()
	if err := WaitReady(inst, 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	p := newPhoneScreen(inst.Serial())

	full, err := p.Screenshot(imgPNG, 0, 0)
	if err != nil || full.Width == 0 || full.Height == 0 {
		t.Fatalf("Screenshot png: %+v %v", full, err)
	}
	t.Logf("pantalla %dx%d rot %d", full.Width, full.Height, full.Rotation)
	small, err := p.Screenshot(imgRGB888, 270, 600)
	if err != nil || len(small.Data) != 270*600*3 {
		t.Fatalf("Screenshot rgb: %d bytes, %v", len(small.Data), err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	frames := 0
	_ = p.StreamScreenshots(ctx, imgRGB888, 135, 300, func(Frame) { frames++; cancel() })
	if frames == 0 {
		t.Fatal("el stream no entrego ningun cuadro")
	}

	// El Device completo sobre la via de telefono: home, abrir ajustes,
	// tocar, deslizar, escribir y leer el arbol.
	dev := &Device{Inst: inst, c: p}
	if err := dev.Key("home"); err != nil {
		t.Fatal(err)
	}
	if err := dev.OpenURL("https://example.com"); err != nil {
		t.Logf("OpenURL (sin navegador en el AVD?): %v", err)
	}
	if err := dev.Tap(full.Width/2, full.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := dev.Swipe(full.Width/2, full.Height*3/4, full.Width/2, full.Height/4, 300); err != nil {
		t.Fatal(err)
	}
	if err := dev.Text("hola versecam"); err != nil {
		t.Fatal(err)
	}
	if err := dev.Text("eñe"); err == nil || !strings.Contains(err.Error(), "tildes") {
		t.Fatalf("texto no ASCII debia fallar con un mensaje claro: %v", err)
	}
	if err := dev.Key("back"); err != nil {
		t.Fatal(err)
	}
	dump, err := dev.UIDump()
	if err != nil || dump == "" {
		t.Fatalf("UIDump: %v", err)
	}
	img, w, h, dw, dh, err := dev.Screenshot(540, 0)
	if err != nil || len(img) == 0 {
		t.Fatalf("Device.Screenshot: %v", err)
	}
	t.Logf("jpeg %dx%d de %dx%d (%d bytes), %d lineas de uidump", w, h, dw, dh, len(img), strings.Count(dump, "\n"))
}
