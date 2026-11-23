package voice

// Voz local: cuando un agente termina su turno, el panel lee la respuesta en
// voz alta usando el sidecar de voz (kokoro TTS, POST /tts -> WAV). Todo
// corre en la maquina; si el sidecar no esta arriba, la voz simplemente no
// suena y el panel avisa al activarla.

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"
	"versecam/internal/ws"
)

var (
	On       atomic.Bool
	speaking atomic.Bool
	// speakingLabel: ticket del worker cuya respuesta esta sonando ("" si es
	// un anuncio generico). Solo vale mientras speaking este en true.
	speakingLabel atomic.Value
)

// currentSpeaking devuelve el ticket que se esta leyendo en voz alta, o ""
// si no hay nada sonando.
func CurrentSpeaking() (string, bool) {
	if !speaking.Load() {
		return "", false
	}
	label, _ := speakingLabel.Load().(string)
	return label, true
}

var speakClient = &http.Client{Timeout: 120 * time.Second}

func Healthy() bool {
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(BaseURL + "/health")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode < 300
}

func voiceTTS(text string) ([]byte, error) {
	resp, err := speakClient.Post(BaseURL+"/tts", "text/plain; charset=utf-8", strings.NewReader(text))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("tts respondio %d", resp.StatusCode)
	}
	return io.ReadAll(resp.Body)
}

func findPlayer() (string, []string) {
	candidates := []struct {
		bin  string
		args []string
	}{
		{"paplay", nil},
		{"aplay", []string{"-q"}},
		{"ffplay", []string{"-nodisp", "-autoexit", "-loglevel", "quiet"}},
	}
	for _, candidate := range candidates {
		if _, err := exec.LookPath(candidate.bin); err == nil {
			return candidate.bin, candidate.args
		}
	}
	return "", nil
}

// speakAsync sintetiza y reproduce en background solo si el toggle de voz
// esta encendido (anuncios automaticos al terminar cada turno). label es el
// ticket del worker que se lee ("" para anuncios genericos).
func SpeakAsync(label, text string) {
	if !On.Load() {
		return
	}
	SpeakNow(label, text)
}

// speakNow sintetiza y reproduce sin mirar el toggle: para lecturas pedidas a
// mano ([V] / :leer). Si ya hay algo sonando se descarta: mejor perder un
// anuncio que encolar un monologo.
func SpeakNow(label, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if !speaking.CompareAndSwap(false, true) {
		return
	}
	speakingLabel.Store(label)
	go speakPipeline(trimForSpeech(text, 600))
}

// speakPipeline sintetiza por trozos y reproduce mientras el sidecar sigue
// trabajando. kokoro tarda casi lo mismo que dura el audio (577 caracteres =
// 27 segundos de sintesis), asi que pedir el texto entero de una vez dejaba
// medio minuto de silencio antes de la primera palabra. Con el primer trozo
// corto la voz arranca en un par de segundos y el resto se va sintetizando
// por detras, siempre por delante de lo que se esta oyendo.
func speakPipeline(text string) {
	defer speaking.Store(false)

	chunks := splitForSpeech(text)
	// Con VERSECAM_TRACE_VOICE=1 queda en el log lo que se manda al sidecar:
	// es la unica forma de distinguir "lo leyo mal" de "eso lo esta leyendo
	// un reproductor viejo que quedo suelto de una version anterior".
	if os.Getenv("VERSECAM_TRACE_VOICE") == "1" {
		fmt.Fprintf(os.Stderr, "[voz] %d trozos: %q\n", len(chunks), text)
	}
	audios := make(chan []byte, len(chunks))
	go func() {
		defer close(audios)
		for _, chunk := range chunks {
			audio, err := voiceTTS(chunk)
			if err != nil || len(audio) == 0 {
				continue
			}
			audios <- audio
		}
	}()

	player, args := findPlayer()
	for audio := range audios {
		if player == "" {
			continue // se drena el canal igual: el sintetizador no se queda colgado
		}
		playWAV(player, args, audio)
	}
}

func playWAV(player string, args []string, audio []byte) {
	tmp, err := os.CreateTemp("", "versecam-voz-*.wav")
	if err != nil {
		return
	}
	defer os.Remove(tmp.Name())
	_, _ = tmp.Write(audio)
	_ = tmp.Close()
	_ = exec.Command(player, append(args, tmp.Name())...).Run()
}

// splitForSpeech parte el texto en frases y las agrupa. El primer grupo es
// corto a proposito (es el que marca cuanto tarda en oirse algo); los
// siguientes son mas largos porque ya suenan encima del audio anterior y unos
// trozos grandes cortan menos la entonacion.
func splitForSpeech(text string) []string {
	const firstChunk, restChunk = 90, 220

	var chunks []string
	var current strings.Builder
	limit := firstChunk
	flush := func() {
		if current.Len() > 0 {
			chunks = append(chunks, strings.TrimSpace(current.String()))
			current.Reset()
			limit = restChunk
		}
	}
	for _, sentence := range splitSentences(text) {
		if current.Len() > 0 && current.Len()+len(sentence) > limit {
			flush()
		}
		if current.Len() > 0 {
			current.WriteString(" ")
		}
		current.WriteString(sentence)
		if current.Len() >= limit {
			flush()
		}
	}
	flush()
	return chunks
}

// splitSentences corta por cierre de oracion conservando el signo, para que la
// voz mantenga la entonacion de cada frase.
func splitSentences(text string) []string {
	var sentences []string
	start := 0
	for i, r := range text {
		if r != '.' && r != '!' && r != '?' && r != ':' && r != ';' {
			continue
		}
		// Un punto seguido de algo que no es espacio suele ser un decimal o
		// una extension de fichero: no es final de frase.
		if i+1 < len(text) && text[i+1] != ' ' {
			continue
		}
		if piece := strings.TrimSpace(text[start : i+1]); piece != "" {
			sentences = append(sentences, piece)
		}
		start = i + 1
	}
	if piece := strings.TrimSpace(text[start:]); piece != "" {
		sentences = append(sentences, piece)
	}
	return sentences
}

// trimForSpeech recorta el texto a maxChars sin cortar a mitad de frase: se
// queda en el ultimo cierre de oracion que quepa, y si no hay ninguno (una
// tabla, una lista) en el ultimo espacio. Cortar en seco dejaba la voz
// terminando en media palabra.
func trimForSpeech(text string, maxChars int) string {
	if len(text) <= maxChars {
		return text
	}
	// maxChars cuenta bytes: ToValidUTF8 tira la rune partida del final para
	// que el sidecar no reciba un byte suelto.
	head := strings.ToValidUTF8(text[:maxChars], "")
	if cut := strings.LastIndexAny(head, ".!?"); cut > maxChars/3 {
		return head[:cut+1]
	}
	if cut := strings.LastIndex(head, " "); cut > 0 {
		return head[:cut]
	}
	return head
}

// voiceAnnounce lee en voz alta la respuesta de los agentes que acaban de
// terminar su turno (working -> waiting).
func Announce(previous map[string]string, view ws.WorkspaceView) {
	if previous == nil || !On.Load() {
		return
	}
	for _, worker := range view.Workers {
		before, known := previous[worker.ID]
		if !known || before != "working" || worker.Agent.Status != "waiting" {
			continue
		}
		reply := ws.ParseReplyForSpeech(ws.AgentOutput(worker.ID, 400))
		if reply == "" {
			reply = "termino y espera instrucciones"
		}
		SpeakAsync(worker.Ticket, worker.Ticket+". "+reply)
	}
}
