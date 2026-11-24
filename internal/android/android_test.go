package android

import (
	"strings"
	"testing"
)

func TestPickConsolePort(t *testing.T) {
	busy := map[int]bool{5554: true, 5557: true, 5672: true}
	p, err := pickConsolePort(func(n int) bool { return busy[n] })
	if err != nil || p != 5558 {
		t.Fatalf("esperaba 5558 (5554 ocupado, 5557 ocupado), dio %d %v", p, err)
	}
	if _, err := pickConsolePort(func(int) bool { return true }); err == nil {
		t.Fatal("sin puertos libres debe fallar")
	}
	// El ultimo par (5680/5681) tambien vale.
	p, err = pickConsolePort(func(n int) bool { return n < 5680 })
	if err != nil || p != 5680 {
		t.Fatalf("esperaba 5680, dio %d %v", p, err)
	}
}

func TestPickGRPCPort(t *testing.T) {
	p, err := pickGRPCPort(5560, func(int) bool { return false })
	if err != nil || p != 8560 {
		t.Fatalf("esperaba 8560, dio %d %v", p, err)
	}
	p, err = pickGRPCPort(5560, func(n int) bool { return n == 8560 || n == 8700 })
	if err != nil || p != 8701 {
		t.Fatalf("esperaba 8701, dio %d %v", p, err)
	}
	if _, err := pickGRPCPort(5560, func(int) bool { return true }); err == nil {
		t.Fatal("sin puertos libres debe fallar")
	}
}

func TestScalePoint(t *testing.T) {
	cases := []struct {
		x, y           float64
		iw, ih, dw, dh int
		wx, wy         int
	}{
		{270, 600, 540, 1200, 1080, 2400, 540, 1200}, // centro
		{0, 0, 540, 1200, 1080, 2400, 0, 0},
		{540, 1200, 540, 1200, 1080, 2400, 1079, 2399}, // borde: se recorta
		{-5, 1300, 540, 1200, 1080, 2400, 0, 2399},     // fuera del cuadro
		{100.4, 33.3, 360, 800, 1080, 2400, 301, 100},  // escala 3, redondeo
		{600, 135, 1200, 540, 2400, 1080, 1200, 270},   // apaisado
		{10, 20, 0, 0, 1080, 2400, 10, 20},             // sin tamaño de cuadro: tal cual
	}
	for _, c := range cases {
		x, y := ScalePoint(c.x, c.y, c.iw, c.ih, c.dw, c.dh)
		if x != c.wx || y != c.wy {
			t.Errorf("ScalePoint(%v,%v,%d,%d,%d,%d) = %d,%d; esperaba %d,%d", c.x, c.y, c.iw, c.ih, c.dw, c.dh, x, y, c.wx, c.wy)
		}
	}
}

func TestFitSize(t *testing.T) {
	cases := []struct{ dw, dh, mw, mh, w, h int }{
		{1080, 2400, 540, 2000, 540, 1200}, // limita el ancho
		{1080, 2400, 1000, 600, 270, 600},  // limita el alto
		{1080, 2400, 4000, 4000, 1080, 2400},
		{1080, 2400, 0, 0, 1080, 2400}, // sin limite: el real
		{2400, 1080, 600, 600, 600, 270},
		{0, 0, 100, 100, 0, 0},
	}
	for _, c := range cases {
		w, h := FitSize(c.dw, c.dh, c.mw, c.mh)
		if w != c.w || h != c.h {
			t.Errorf("FitSize(%d,%d,%d,%d) = %d,%d; esperaba %d,%d", c.dw, c.dh, c.mw, c.mh, w, h, c.w, c.h)
		}
	}
}

func TestPickAVD(t *testing.T) {
	avds := []string{"A_35", "B_36"}
	if a, err := PickAVD("", avds); err != nil || a != "A_35" {
		t.Fatalf("por defecto el primero: %q %v", a, err)
	}
	if a, err := PickAVD("B_36", avds); err != nil || a != "B_36" {
		t.Fatalf("el configurado: %q %v", a, err)
	}
	if _, err := PickAVD("C", avds); err == nil || !strings.Contains(err.Error(), "A_35, B_36") {
		t.Fatalf("uno que no existe debe fallar listando los que hay: %v", err)
	}
	if _, err := PickAVD("", nil); err == nil {
		t.Fatal("sin AVDs debe fallar")
	}
}

func TestCmdlineHasPort(t *testing.T) {
	cmd := []byte("/sdk/qemu-system-x86_64-headless\x00-avd\x00X\x00-port\x005560\x00-grpc\x008560\x00")
	if !cmdlineHasPort(cmd, 5560) {
		t.Fatal("debia encontrar -port 5560")
	}
	if cmdlineHasPort(cmd, 8560) || cmdlineHasPort(cmd, 5562) {
		t.Fatal("solo vale el valor de -port")
	}
	if cmdlineHasPort([]byte("bash\x00"), 5560) {
		t.Fatal("otro programa no es el emulador")
	}
}

func TestEmulatorArgs(t *testing.T) {
	got := strings.Join(emulatorArgs("Velocity_35", 5560, 8560), " ")
	for _, want := range []string{"-avd Velocity_35", "-no-window", "-read-only", "-port 5560", "-grpc 8560", "-grpc-use-token"} {
		if !strings.Contains(got, want) {
			t.Errorf("faltan %q en %q", want, got)
		}
	}
}

func TestShellQuote(t *testing.T) {
	cases := map[string]string{
		"https://a.co/?x=1&y=2": `'https://a.co/?x=1&y=2'`,
		"it's":                  `'it'\''s'`,
		"":                      `''`,
	}
	for in, want := range cases {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %s; esperaba %s", in, got, want)
		}
	}
}

func TestKeyName(t *testing.T) {
	cases := map[string]string{"back": "GoBack", "HOME": "GoHome", " recents ": "AppSwitch", "enter": "Enter", "ArrowDown": "ArrowDown"}
	for in, want := range cases {
		if got := KeyName(in); got != want {
			t.Errorf("KeyName(%q) = %q; esperaba %q", in, got, want)
		}
	}
}

func TestProtobufImage(t *testing.T) {
	// Image{format: ImageFormat{format: RGB888, rotation: {LANDSCAPE}, width: 4, height: 2}, image: ..., seq: 7}
	rot := pbInt(nil, 1, 1)
	format := pbInt(nil, 1, imgRGB888)
	format = pbBytes(format, 2, rot)
	format = pbInt(format, 3, 4)
	format = pbInt(format, 4, 2)
	data := make([]byte, 4*2*3)
	msg := pbBytes(nil, 1, format)
	msg = pbBytes(msg, 4, data)
	msg = pbInt(msg, 5, 7)
	f, err := parseImage(msg)
	if err != nil {
		t.Fatal(err)
	}
	if f.Format != imgRGB888 || f.Width != 4 || f.Height != 2 || f.Rotation != 1 || len(f.Data) != 24 || f.Seq != 7 {
		t.Fatalf("cuadro mal leido: %+v", f)
	}
	if _, err := rgbToJPEG(f, 80); err != nil {
		t.Fatalf("jpeg: %v", err)
	}
	if _, err := parseImage([]byte{0x0a, 0x10}); err == nil {
		t.Fatal("un mensaje cortado debe fallar")
	}
	// imageFormat: campos 1, 3 y 4; los ceros no se escriben.
	if got := imageFormat(imgPNG, 0, 0); len(got) != 0 {
		t.Fatalf("PNG sin tamaño debe ser un mensaje vacio: %x", got)
	}
	if got := imageFormat(imgRGB888, 540, 1200); string(got) != string([]byte{0x08, 0x02, 0x18, 0x9c, 0x04, 0x20, 0xb0, 0x09}) {
		t.Fatalf("imageFormat: %x", got)
	}
}

func TestGRPCFrame(t *testing.T) {
	f := grpcFrame([]byte{1, 2, 3})
	if string(f) != string([]byte{0, 0, 0, 0, 3, 1, 2, 3}) {
		t.Fatalf("marco: %x", f)
	}
	got, err := readMsg(strings.NewReader(string(f)))
	if err != nil || string(got) != string([]byte{1, 2, 3}) {
		t.Fatalf("readMsg: %x %v", got, err)
	}
}

const sampleDump = `<?xml version='1.0' encoding='UTF-8' standalone='yes' ?><hierarchy rotation="0">
<node index="0" text="" resource-id="" class="android.widget.FrameLayout" package="com.app" content-desc="" checkable="false" checked="false" clickable="false" enabled="true" focusable="false" focused="false" scrollable="false" long-clickable="false" password="false" selected="false" bounds="[0,0][1080,2400]">
  <node index="0" text="" resource-id="android:id/content" class="android.widget.FrameLayout" package="com.app" content-desc="" checkable="false" checked="false" clickable="false" enabled="true" focusable="false" focused="false" scrollable="false" long-clickable="false" password="false" selected="false" bounds="[0,0][1080,2400]">
    <node index="0" text="Ordenes de recibo" resource-id="com.app:id/title" class="android.widget.TextView" package="com.app" content-desc="" checkable="false" checked="false" clickable="false" enabled="true" focusable="false" focused="false" scrollable="false" long-clickable="false" password="false" selected="false" bounds="[189,160][630,245]" />
    <node index="1" text="" resource-id="com.app:id/search" class="android.widget.EditText" package="com.app" content-desc="Buscar producto" checkable="false" checked="false" clickable="true" enabled="true" focusable="true" focused="true" scrollable="false" long-clickable="false" password="false" selected="false" bounds="[43,476][1037,620]" />
    <node index="2" text="" resource-id="" class="android.widget.ScrollView" package="com.app" content-desc="" checkable="false" checked="false" clickable="false" enabled="true" focusable="false" focused="false" scrollable="true" long-clickable="false" password="false" selected="false" bounds="[0,700][1080,2000]">
      <node index="0" text="" resource-id="" class="android.view.ViewGroup" package="com.app" content-desc="" checkable="false" checked="false" clickable="false" enabled="true" focusable="false" focused="false" scrollable="false" long-clickable="false" password="false" selected="false" bounds="[0,700][1080,900]">
        <node index="0" text="Buscar" resource-id="" class="android.widget.Button" package="com.app" content-desc="" checkable="false" checked="false" clickable="true" enabled="false" focusable="true" focused="false" scrollable="false" long-clickable="false" password="false" selected="false" bounds="[739,636][1041,732]" />
        <node index="1" text="Recordarme" resource-id="" class="android.widget.CheckBox" package="com.app" content-desc="" checkable="true" checked="true" clickable="true" enabled="true" focusable="true" focused="false" scrollable="false" long-clickable="false" password="false" selected="false" bounds="[40,760][400,820]" />
      </node>
    </node>
  </node>
</node>
</hierarchy>`

func TestFormatUIDump(t *testing.T) {
	out, err := FormatUIDump([]byte("UI hierchary dumped to: /dev/tty\n" + sampleDump))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`- TextView "Ordenes de recibo" id=title [189,160][630,245] centro=(409,202)`,
		`- EditText desc="Buscar producto" id=search [43,476][1037,620] centro=(540,548) [clic,editable,foco]`,
		`- ScrollView [0,700][1080,2000] centro=(540,1350) [scroll]`,
		`  - Button "Buscar" [739,636][1041,732] centro=(890,684) [clic,deshabilitado]`,
		`  - CheckBox "Recordarme" [40,760][400,820] centro=(220,790) [clic,marcado]`,
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != len(want) {
		t.Fatalf("esperaba %d lineas, salieron %d:\n%s", len(want), len(lines), out)
	}
	for i := range want {
		if lines[i] != want[i] {
			t.Errorf("linea %d:\n got  %s\n want %s", i, lines[i], want[i])
		}
	}
	// Los contenedores sin nada propio (FrameLayout, ViewGroup, content) no salen.
	if strings.Contains(out, "FrameLayout") || strings.Contains(out, "ViewGroup") {
		t.Errorf("salieron contenedores vacios:\n%s", out)
	}
	if _, err := FormatUIDump([]byte("<hierarchy><node")); err == nil {
		t.Error("un XML cortado debe fallar")
	}
}

func TestParseBounds(t *testing.T) {
	x1, y1, x2, y2, ok := parseBounds("[0,128][1080,2337]")
	if !ok || x1 != 0 || y1 != 128 || x2 != 1080 || y2 != 2337 {
		t.Fatalf("parseBounds: %d %d %d %d %v", x1, y1, x2, y2, ok)
	}
	if _, _, _, _, ok := parseBounds("0,0,1,1"); ok {
		t.Fatal("formato invalido")
	}
}

func TestParseDiscovery(t *testing.T) {
	raw := []byte("grpc.port=8554\ngrpc.allowlist=/x.json\ngrpc.token=abc+/=9\nport.serial=5554\n")
	tok, port := parseDiscovery(raw)
	if tok != "abc+/=9" || port != 8554 {
		t.Fatalf("parseDiscovery: %q %d", tok, port)
	}
	if tok, port := parseDiscovery([]byte("avd.name=X\n")); tok != "" || port != 0 {
		t.Fatalf("sin grpc: %q %d", tok, port)
	}
}

func TestFocusReady(t *testing.T) {
	cases := map[string]bool{
		"  mCurrentFocus=Window{a1b2 u0 com.google.android.apps.nexuslauncher/com.google.android.apps.nexuslauncher.NexusLauncherActivity}": true,
		"  mCurrentFocus=null":                                false,
		"  mCurrentFocus=Window{c3 u0 NotificationShade}":     false,
		"  mCurrentFocus=Window{d4 u0 Splash Screen com.app}": false,
		"": false,
	}
	for in, want := range cases {
		if got := focusReady(in); got != want {
			t.Errorf("focusReady(%q) = %v", in, got)
		}
	}
}
