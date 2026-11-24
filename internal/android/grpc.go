package android

// Cliente gRPC del emulador (servicio android.emulation.control.
// EmulatorController, proto en $SDK/emulator/lib/emulator_controller.proto)
// sobre HTTP/2 sin TLS (h2c) con golang.org/x/net/http2. El emulador escucha
// con -grpc <puerto> -grpc-use-token (solo en 127.0.0.1): cada llamada lleva el token
// que el emulador publica en su archivo de descubrimiento como Bearer.

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/http2"
)

const grpcService = "/android.emulation.control.EmulatorController/"

type grpcClient struct {
	base string
	pid  int
	port int
	hc   *http.Client

	tokMu sync.Mutex
	token string
}

func newGRPC(pid, port int) *grpcClient {
	tr := &http2.Transport{
		AllowHTTP: true,
		DialTLSContext: func(ctx context.Context, network, addr string, _ *tls.Config) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, addr)
		},
		ReadIdleTimeout: 20 * time.Second,
	}
	return &grpcClient{
		base: fmt.Sprintf("http://127.0.0.1:%d", port),
		pid:  pid,
		port: port,
		hc:   &http.Client{Transport: tr},
	}
}

// authToken: el token que el emulador genero para este arranque. Con
// -grpc-use-token lo publica en su archivo de descubrimiento
// ($XDG_RUNTIME_DIR/avd/running/pid_<pid>.ini, grpc.token=...), que aparece
// unos segundos despues de lanzarlo; mientras tanto no hay token.
func (c *grpcClient) authToken() string {
	c.tokMu.Lock()
	defer c.tokMu.Unlock()
	if c.token == "" {
		c.token = discoveryToken(c.pid, c.port)
	}
	return c.token
}

func discoveryDirs() []string {
	var dirs []string
	if v := os.Getenv("XDG_RUNTIME_DIR"); v != "" {
		dirs = append(dirs, filepath.Join(v, "avd", "running"))
	}
	dirs = append(dirs, filepath.Join("/run/user", strconv.Itoa(os.Getuid()), "avd", "running"))
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".android", "avd", "running"))
	}
	return dirs
}

// discoveryToken busca grpc.token en el archivo del pid o, si no esta, en el
// que declare grpc.port=port.
func discoveryToken(pid, port int) string {
	for _, dir := range discoveryDirs() {
		if raw, err := os.ReadFile(filepath.Join(dir, fmt.Sprintf("pid_%d.ini", pid))); err == nil {
			if tok, p := parseDiscovery(raw); tok != "" && (p == 0 || p == port) {
				return tok
			}
		}
		matches, _ := filepath.Glob(filepath.Join(dir, "pid_*.ini"))
		for _, m := range matches {
			raw, err := os.ReadFile(m)
			if err != nil {
				continue
			}
			if tok, p := parseDiscovery(raw); tok != "" && p == port {
				return tok
			}
		}
	}
	return ""
}

// parseDiscovery: grpc.token y grpc.port de un pid_<pid>.ini.
func parseDiscovery(raw []byte) (token string, port int) {
	for _, line := range strings.Split(string(raw), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "grpc.token":
			token = strings.TrimSpace(v)
		case "grpc.port":
			port, _ = strconv.Atoi(strings.TrimSpace(v))
		}
	}
	return token, port
}

func grpcFrame(msg []byte) []byte {
	out := make([]byte, 5, 5+len(msg))
	binary.BigEndian.PutUint32(out[1:], uint32(len(msg)))
	return append(out, msg...)
}

func (c *grpcClient) request(ctx context.Context, method string, msg []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+grpcService+method, bytes.NewReader(grpcFrame(msg)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("TE", "trailers")
	if tok := c.authToken(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	res, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("grpc %s: HTTP %d", method, res.StatusCode)
	}
	// Errores sin cuerpo llegan como "trailers-only" en los encabezados.
	if st := res.Header.Get("Grpc-Status"); st != "" && st != "0" {
		res.Body.Close()
		return nil, fmt.Errorf("grpc %s: status %s %s", method, st, res.Header.Get("Grpc-Message"))
	}
	return res, nil
}

// readMsg lee un mensaje enmarcado de gRPC. io.EOF al terminar el stream.
func readMsg(r io.Reader) ([]byte, error) {
	var head [5]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return nil, err
	}
	if head[0] != 0 {
		return nil, errors.New("grpc: mensaje comprimido no soportado")
	}
	n := binary.BigEndian.Uint32(head[1:])
	if n > 64<<20 {
		return nil, errors.New("grpc: mensaje demasiado grande")
	}
	buf := make([]byte, n)
	_, err := io.ReadFull(r, buf)
	return buf, err
}

func trailerErr(method string, res *http.Response) error {
	st := res.Trailer.Get("Grpc-Status")
	if st == "" {
		st = res.Header.Get("Grpc-Status")
	}
	if st == "" || st == "0" {
		return nil
	}
	msg := res.Trailer.Get("Grpc-Message")
	return fmt.Errorf("grpc %s: status %s %s", method, st, msg)
}

// unary hace una llamada simple y devuelve la respuesta.
func (c *grpcClient) unary(method string, msg []byte, timeout time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	res, err := c.request(ctx, method, msg)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	out, err := readMsg(res.Body)
	if err != nil && err != io.EOF {
		return nil, fmt.Errorf("grpc %s: %w", method, err)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	if err := trailerErr(method, res); err != nil {
		return nil, err
	}
	return out, nil
}

// --- mensajes -----------------------------------------------------------------

const (
	imgPNG    = 0
	imgRGB888 = 2
)

// Frame es una captura de la pantalla.
type Frame struct {
	Format   int // imgPNG / imgRGB888
	Width    int
	Height   int
	Rotation int // 0 vertical, 1 apaisado, 2 vertical invertido, 3 apaisado invertido
	Data     []byte
	Seq      int
}

func imageFormat(format, width, height int) []byte {
	var b []byte
	b = pbInt(b, 1, int64(format))
	b = pbInt(b, 3, int64(width))
	b = pbInt(b, 4, int64(height))
	return b
}

func parseImage(b []byte) (Frame, error) {
	var f Frame
	err := pbFields(b, func(fl pbField) {
		switch fl.num {
		case 1: // ImageFormat
			_ = pbFields(fl.bytes, func(g pbField) {
				switch g.num {
				case 1:
					f.Format = int(g.u)
				case 2: // Rotation
					_ = pbFields(g.bytes, func(r pbField) {
						if r.num == 1 {
							f.Rotation = int(r.u)
						}
					})
				case 3:
					f.Width = int(g.u)
				case 4:
					f.Height = int(g.u)
				}
			})
		case 2:
			if f.Width == 0 {
				f.Width = int(fl.u)
			}
		case 3:
			if f.Height == 0 {
				f.Height = int(fl.u)
			}
		case 4:
			f.Data = fl.bytes
		case 5:
			f.Seq = int(fl.u)
		}
	})
	return f, err
}

// Screenshot: una captura. width/height 0 = resolucion real del dispositivo.
func (c *grpcClient) Screenshot(format, width, height int) (Frame, error) {
	raw, err := c.unary("getScreenshot", imageFormat(format, width, height), 10*time.Second)
	if err != nil {
		return Frame{}, err
	}
	return parseImage(raw)
}

// StreamScreenshots: cuadros cada vez que cambia la pantalla, hasta que ctx
// se cancele o se corte la conexion.
func (c *grpcClient) StreamScreenshots(ctx context.Context, format, width, height int, fn func(Frame)) error {
	res, err := c.request(ctx, "streamScreenshot", imageFormat(format, width, height))
	if err != nil {
		return err
	}
	defer res.Body.Close()
	for {
		raw, err := readMsg(res.Body)
		if err != nil {
			if err == io.EOF {
				return trailerErr("streamScreenshot", res)
			}
			return err
		}
		f, err := parseImage(raw)
		if err != nil {
			return err
		}
		fn(f)
	}
}

// Touch: un dedo (id) en x,y; pressure 0 lo levanta.
func (c *grpcClient) Touch(x, y, id, pressure int) error {
	var t []byte
	t = pbInt(t, 1, int64(x))
	t = pbInt(t, 2, int64(y))
	t = pbInt(t, 3, int64(id))
	t = pbInt(t, 4, int64(pressure))
	_, err := c.unary("sendTouch", pbBytes(nil, 1, t), 3*time.Second)
	return err
}

// Key manda una tecla por nombre DOM (Enter, Backspace, ArrowUp, GoBack,
// GoHome, AppSwitch, Power...) como keypress.
func (c *grpcClient) Key(key string) error {
	var b []byte
	b = pbInt(b, 2, 2) // keypress
	b = pbString(b, 4, key)
	_, err := c.unary("sendKey", b, 3*time.Second)
	return err
}

// Text escribe texto (lo que el emulador sepa traducir a teclas).
func (c *grpcClient) Text(s string) error {
	var b []byte
	b = pbInt(b, 2, 2)
	b = pbString(b, 5, s)
	_, err := c.unary("sendKey", b, 5*time.Second)
	return err
}

// SetClipboard pone texto en el portapapeles del dispositivo (ClipData.text).
func (c *grpcClient) SetClipboard(s string) error {
	_, err := c.unary("setClipboard", pbString(nil, 1, s), 3*time.Second)
	return err
}

// Booted: EmulatorStatus.booted.
func (c *grpcClient) Booted() (bool, error) {
	raw, err := c.unary("getStatus", nil, 3*time.Second)
	if err != nil {
		return false, err
	}
	booted := false
	err = pbFields(raw, func(f pbField) {
		if f.num == 3 {
			booted = f.u != 0
		}
	})
	return booted, err
}
