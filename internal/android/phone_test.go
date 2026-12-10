package android

import (
	"testing"
	"time"
)

func TestParseDevices(t *testing.T) {
	out := "List of devices attached\n" +
		"emulator-5554          device product:sdk model:sdk_gphone64 device:emu64 transport_id:1\n" +
		"192.168.1.40:37199     device product:a52 model:SM_A525M device:a52q transport_id:3\n" +
		"R58N12ABC              unauthorized usb:1-1 transport_id:4\n" +
		"* daemon started successfully\n"
	got := parseDevices(out)
	if len(got) != 3 {
		t.Fatalf("esperaba 3 dispositivos, hay %d: %+v", len(got), got)
	}
	if !got[0].Emulator || got[0].WiFi {
		t.Errorf("emulador mal clasificado: %+v", got[0])
	}
	if got[1].Model != "SM A525M" || !got[1].WiFi || got[1].Emulator || got[1].State != "device" {
		t.Errorf("telefono wifi mal leido: %+v", got[1])
	}
	if got[2].State != "unauthorized" || got[2].WiFi {
		t.Errorf("telefono usb mal leido: %+v", got[2])
	}
}

func TestGestureCmd(t *testing.T) {
	cases := []struct {
		x0, y0, x1, y1 int
		held           time.Duration
		want           string
	}{
		{100, 200, 102, 201, 60 * time.Millisecond, "input tap 100 200"},
		{100, 900, 100, 300, 300 * time.Millisecond, "input swipe 100 900 100 300 300"},
		{50, 50, 50, 50, 900 * time.Millisecond, "input swipe 50 50 50 50 900"},
		{0, 0, 0, 500, 10 * time.Millisecond, "input swipe 0 0 0 500 80"},
	}
	for _, c := range cases {
		if got := gestureCmd(c.x0, c.y0, c.x1, c.y1, c.held); got != c.want {
			t.Errorf("gestureCmd(%v) = %q, esperaba %q", c, got, c.want)
		}
	}
}

func TestPhoneSerial(t *testing.T) {
	inst := Instance{Phone: "192.168.1.40:37199"}
	if inst.Serial() != "192.168.1.40:37199" || !inst.Active() {
		t.Fatalf("serial/active del telefono: %q %v", inst.Serial(), inst.Active())
	}
	if (Instance{Console: 5554, PID: 10}).Serial() != "emulator-5554" {
		t.Fatal("el serial del emulador cambio")
	}
	if adbText("hola mundo 1") != "hola%smundo%s1" {
		t.Fatal("adbText no escapa espacios")
	}
}
