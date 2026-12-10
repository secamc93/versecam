package vcmcp

// Herramientas android_* del MCP de versecam: manejan el emulador del
// worktree, el mismo que el usuario ve en el panel Android de la app. El
// emulador arranca con la primera herramienta (si el panel no lo habia
// abierto ya) y la app abre el panel para que el usuario vea a la IA probar.

import (
	"encoding/base64"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"versecam/internal/android"
	"versecam/internal/config"
	"versecam/internal/uievents"
)

// imageHandler devuelve el contenido MCP completo (texto + imagen).
type imageHandler func(s *server, args map[string]any) ([]map[string]any, error)

var imageHandlers = map[string]imageHandler{}

func coord(desc string) map[string]any { return num(desc) }

var androidToolDefs = []toolDef{
	{"android_screenshot", "Captura de la pantalla del emulador Android del worktree (el que el usuario ve en el panel Android de versecam). Devuelve la imagen reducida y la escala para pasar a coordenadas del dispositivo. Arranca el emulador si estaba apagado (puede tardar). Para saber donde tocar es mas preciso android_ui_dump.",
		map[string]any{"max_width": num("Ancho maximo de la imagen, por defecto 540.")}, nil, nil},
	{"android_ui_dump", "Arbol de la pantalla actual del emulador (uiautomator): textos, descripciones, ids, limites [x1,y1][x2,y2], centro=(x,y) y acciones (clic, scroll, editable). Las coordenadas son del dispositivo: usa el centro con android_tap.",
		nil, nil, toolAndroidUIDump},
	{"android_tap", "Toca la pantalla del emulador en coordenadas del dispositivo (las de android_ui_dump; las de android_screenshot multiplicadas por su escala).",
		map[string]any{"x": coord("X en pixeles del dispositivo."), "y": coord("Y en pixeles del dispositivo.")},
		[]string{"x", "y"}, toolAndroidTap},
	{"android_swipe", "Desliza el dedo de (x1,y1) a (x2,y2) en coordenadas del dispositivo (scroll, cerrar paneles, arrastrar). Para bajar en una lista: de abajo hacia arriba.",
		map[string]any{"x1": coord("X inicial."), "y1": coord("Y inicial."), "x2": coord("X final."), "y2": coord("Y final."),
			"duration_ms": num("Duracion del gesto, por defecto 300.")},
		[]string{"x1", "y1", "x2", "y2"}, toolAndroidSwipe},
	{"android_type", "Escribe texto en el campo que tiene el foco (tocalo antes con android_tap). Acepta tildes y eñes.",
		map[string]any{"text": str("Texto a escribir."), "enter": map[string]any{"type": "boolean", "description": "Pulsar Enter al final."}},
		[]string{"text"}, toolAndroidType},
	{"android_key", "Pulsa una tecla del dispositivo: back, home, recents, enter, backspace, delete, tab, escape, up, down, left, right, power, menu, volume_up, volume_down (o un nombre de tecla DOM como ArrowDown).",
		map[string]any{"key": str("Tecla."), "times": num("Veces, por defecto 1 (maximo 50).")},
		[]string{"key"}, toolAndroidKey},
	{"android_open_url", "Abre una URL o deep link en el emulador (la app que la atienda: Chrome o la app del proyecto). Para un servidor del worktree usa http://10.0.2.2:<puerto> (10.0.2.2 es el localhost de la maquina vista desde el emulador).",
		map[string]any{"url": str("URL o deep link.")}, []string{"url"}, toolAndroidOpenURL},
	{"android_install_apk", "Instala (o reinstala, conservando datos) un APK en el emulador del worktree.",
		map[string]any{"path": str("Ruta del .apk, absoluta o relativa a la raiz del worktree.")}, []string{"path"}, toolAndroidInstall},
}

// Telefono fisico por Wi-Fi o USB (android/phone.go): en vez del emulador,
// las herramientas android_* y el panel usan el telefono atado al worktree.
var phoneToolDefs = []toolDef{
	{"android_devices", "Lista los dispositivos Android que adb ve (telefonos por USB o Wi-Fi y emuladores) y cual esta atado a este worktree. Usala antes de android_connect.",
		nil, nil, toolAndroidDevices},
	{"android_pair", "Empareja un telefono por Wi-Fi, una sola vez por telefono (Android 11+). Pidele al usuario: Ajustes > Opciones de desarrollador > Depuracion inalambrica > 'Vincular dispositivo con codigo de vinculacion', y que te dicte la IP:puerto y el codigo de 6 digitos de ESA ventana. El telefono y este computador deben estar en la misma red Wi-Fi.",
		map[string]any{"address": str("IP:puerto que muestra la ventana de vinculacion (p.ej. 192.168.1.40:37123)."), "code": str("Codigo de vinculacion de 6 digitos.")},
		[]string{"address", "code"}, toolAndroidPair},
	{"android_connect", "Conecta un telefono y lo ata a este worktree: desde ahi android_* y el panel Android de versecam usan el telefono en vez del emulador (el emulador del worktree se apaga). address es la IP:puerto de la pantalla principal de Depuracion inalambrica (NO el de vincular), o el serial de un telefono por USB (de android_devices). Si nunca se emparejo, primero android_pair.",
		map[string]any{"address": str("IP:puerto de Depuracion inalambrica, o serial USB.")},
		[]string{"address"}, toolAndroidConnect},
	{"android_disconnect", "Suelta el telefono de este worktree: android_* vuelve a usar el emulador. No desconecta el telefono de adb (otro worktree puede usarlo).",
		nil, nil, toolAndroidDisconnect},
}

func init() {
	androidToolDefs = append(androidToolDefs, phoneToolDefs...)
	toolDefs = append(toolDefs, androidToolDefs...)
	for _, t := range androidToolDefs {
		if t.fn != nil {
			ownHandlers[t.name] = t.fn
		}
	}
	imageHandlers["android_screenshot"] = toolAndroidScreenshot
}

// device: el emulador del worktree, arrancandolo y esperando si hace falta.
func (s *server) device() (*android.Device, error) {
	s.andMu.Lock()
	defer s.andMu.Unlock()
	_ = uievents.Push(s.ws, uievents.Event{Kind: "android", Worker: s.worker})
	if s.andDev != nil && s.andDev.Inst.Alive() {
		android.Touch(s.ws, s.worker)
		return s.andDev, nil
	}
	dev, err := android.Ensure(s.ws, s.worker, config.AndroidAVD, 4*time.Minute)
	if err != nil {
		return nil, err
	}
	s.andDev = dev
	return dev, nil
}

func argNum(args map[string]any, key string) (int, bool) {
	f, ok := args[key].(float64)
	return int(f), ok
}

func toolAndroidScreenshot(s *server, args map[string]any) ([]map[string]any, error) {
	dev, err := s.device()
	if err != nil {
		return nil, err
	}
	maxW := argInt(args, "max_width", 540, 1440)
	img, w, h, devW, devH, err := dev.Screenshot(maxW, 0)
	if err != nil {
		return nil, err
	}
	scale := float64(devW) / float64(w)
	text := fmt.Sprintf("emulador %s (%s): imagen %dx%d, dispositivo %dx%d. Coordenadas del dispositivo = imagen x %.3g.",
		dev.Inst.AVD, dev.Inst.Serial(), w, h, devW, devH, scale)
	return []map[string]any{
		{"type": "image", "data": base64.StdEncoding.EncodeToString(img), "mimeType": "image/jpeg"},
		{"type": "text", "text": text},
	}, nil
}

func toolAndroidUIDump(s *server, _ map[string]any) (string, error) {
	dev, err := s.device()
	if err != nil {
		return "", err
	}
	return dev.UIDump()
}

func toolAndroidTap(s *server, args map[string]any) (string, error) {
	x, okx := argNum(args, "x")
	y, oky := argNum(args, "y")
	if !okx || !oky {
		return "", errors.New("faltan x e y")
	}
	dev, err := s.device()
	if err != nil {
		return "", err
	}
	if err := dev.Tap(x, y); err != nil {
		return "", err
	}
	return fmt.Sprintf("toque en (%d,%d)", x, y), nil
}

func toolAndroidSwipe(s *server, args map[string]any) (string, error) {
	var v [4]int
	for i, k := range []string{"x1", "y1", "x2", "y2"} {
		n, ok := argNum(args, k)
		if !ok {
			return "", errors.New("falta " + k)
		}
		v[i] = n
	}
	ms := argInt(args, "duration_ms", 300, 5000)
	dev, err := s.device()
	if err != nil {
		return "", err
	}
	if err := dev.Swipe(v[0], v[1], v[2], v[3], ms); err != nil {
		return "", err
	}
	return fmt.Sprintf("deslizado de (%d,%d) a (%d,%d) en %d ms", v[0], v[1], v[2], v[3], ms), nil
}

func toolAndroidType(s *server, args map[string]any) (string, error) {
	text, _ := args["text"].(string)
	if text == "" {
		return "", errors.New("falta text")
	}
	dev, err := s.device()
	if err != nil {
		return "", err
	}
	if err := dev.Text(text); err != nil {
		return "", err
	}
	if enter, _ := args["enter"].(bool); enter {
		if err := dev.Key("enter"); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("escrito %q", text), nil
}

func toolAndroidKey(s *server, args map[string]any) (string, error) {
	key := argStr(args, "key")
	if key == "" {
		return "", errors.New("falta key")
	}
	times := argInt(args, "times", 1, 50)
	dev, err := s.device()
	if err != nil {
		return "", err
	}
	for i := 0; i < times; i++ {
		if err := dev.Key(key); err != nil {
			return "", err
		}
		if times > 1 {
			time.Sleep(60 * time.Millisecond)
		}
	}
	return fmt.Sprintf("tecla %s x%d", android.KeyName(key), times), nil
}

func toolAndroidOpenURL(s *server, args map[string]any) (string, error) {
	u := argStr(args, "url")
	dev, err := s.device()
	if err != nil {
		return "", err
	}
	if err := dev.OpenURL(u); err != nil {
		return "", err
	}
	return "abierto en el emulador: " + u, nil
}

func toolAndroidInstall(s *server, args map[string]any) (string, error) {
	path := argStr(args, "path")
	if path == "" {
		return "", errors.New("falta path")
	}
	if !filepath.IsAbs(path) {
		_, entry, err := s.target(nil)
		if err != nil {
			return "", err
		}
		path = filepath.Join(entry.Root, path)
	}
	dev, err := s.device()
	if err != nil {
		return "", err
	}
	out, err := dev.Install(path)
	if err != nil {
		return "", err
	}
	return "instalado " + filepath.Base(path) + ": " + strings.TrimSpace(out), nil
}

func toolAndroidDevices(s *server, _ map[string]any) (string, error) {
	list, err := android.Phones()
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if phone, ok := android.AttachedPhone(s.ws, s.worker); ok {
		fmt.Fprintf(&b, "atado a este worktree: telefono %s (%s)\n", phone.Phone, phone.AVD)
	} else {
		b.WriteString("atado a este worktree: el emulador (ningun telefono)\n")
	}
	if len(list) == 0 {
		b.WriteString("adb no ve ningun dispositivo. Para un telefono por Wi-Fi: android_pair (una vez) y android_connect.\n")
		return b.String(), nil
	}
	for _, d := range list {
		kind := "telefono USB"
		switch {
		case d.Emulator:
			kind = "emulador"
		case d.WiFi:
			kind = "telefono Wi-Fi"
		}
		fmt.Fprintf(&b, "- %s: %s, %s", d.Serial, kind, d.State)
		if d.Model != "" {
			fmt.Fprintf(&b, ", %s", d.Model)
		}
		if d.State == "unauthorized" {
			b.WriteString(" (el usuario debe aceptar la depuracion en el telefono)")
		}
		b.WriteString("\n")
	}
	return b.String(), nil
}

func toolAndroidPair(_ *server, args map[string]any) (string, error) {
	out, err := android.Pair(argStr(args, "address"), argStr(args, "code"))
	if err != nil {
		return "", err
	}
	return out + "\nEmparejado. Ahora android_connect con la IP:puerto de la pantalla principal de Depuracion inalambrica (es otro puerto).", nil
}

func toolAndroidConnect(s *server, args map[string]any) (string, error) {
	addr := strings.TrimSpace(argStr(args, "address"))
	if strings.Contains(addr, ":") {
		if _, err := android.Connect(addr); err != nil {
			return "", err
		}
		// El telefono tarda un instante en aparecer como "device".
		time.Sleep(time.Second)
	}
	inst, err := android.AttachPhone(s.ws, s.worker, addr)
	if err != nil {
		return "", err
	}
	s.andMu.Lock()
	s.andDev = nil
	s.andMu.Unlock()
	_ = uievents.Push(s.ws, uievents.Event{Kind: "android", Worker: s.worker})
	return fmt.Sprintf("telefono %s (%s) atado a este worktree: android_* y el panel Android lo usan ahora. Para un servidor de este computador usa su IP en la red (no 10.0.2.2, que es solo del emulador).", inst.Phone, inst.AVD), nil
}

func toolAndroidDisconnect(s *server, _ map[string]any) (string, error) {
	ok, err := android.DetachPhone(s.ws, s.worker)
	if err != nil {
		return "", err
	}
	s.andMu.Lock()
	s.andDev = nil
	s.andMu.Unlock()
	if !ok {
		return "no habia telefono atado: este worktree ya usa el emulador", nil
	}
	return "telefono suelto: android_* vuelve a usar el emulador del worktree", nil
}
