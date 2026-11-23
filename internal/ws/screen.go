package ws

import (
	"regexp"
	"strconv"
	"strings"
	"versecam/internal/tmuxx"
)

// El TUI de Claude Code no expone un API de estado, asi que el panel lee la
// pantalla. Dos anclas estables:
//   - la ultima linea de prompt (el chevron U+276F seguido del texto) es la
//     tarea que se le pidio al agente
//   - la linea de trabajo ("Doodling..." con los segundos entre parentesis)
//     solo existe mientras el agente esta pensando
//
// El texto del spinner cambia con la version del CLI y hay que aguantar las
// tres formas que se han visto:
//
//	"* Deliberating... (7m 50s . 34.9k tokens)"   verbo suelto
//	"* Dando comparativo propio a Siigo... (13m 17s)"  la tarea en curso
//	"* Sauteed for 7s . 1 shell still running"    turno terminado
//
// De ahi que la actividad sea una frase (no una palabra), que pueda traer
// acentos y que el tiempo venga en horas/minutos/segundos: con "(\d+)s" pelado
// el panel perdia el estado en cuanto el agente pasaba del minuto.
var (
	promptLine = regexp.MustCompile(`(?m)^\s*\x{276f}\s+(\S.*?)\s*$`)
	// La statusline de Claude pinta el contexto exacto: "ctx:[...] 19% 1/1000.0k".
	ctxLine     = regexp.MustCompile(`ctx:\[[^\]]*\]\s*(\d+)%`)
	workingLine = regexp.MustCompile(`(?m)^\s*\S{1,3}\s+(\S[^\x{2026}]{0,79}?)\x{2026}\s*\(` + elapsedPattern)
	doneLine    = regexp.MustCompile(`(?m)^\s*\S{1,3}\s+\S[^(\x{2026}]{0,79}? for ` + elapsedPattern + `([^\n]*)`)
)

// elapsedPattern captura "45s", "7m 50s" y "1h 02m 03s" en tres grupos.
const elapsedPattern = `(?:(\d+)h\s*)?(?:(\d+)m\s*)?(\d+)s`

// elapsedSeconds suma los grupos de elapsedPattern, que empiezan en base.
func elapsedSeconds(match []string, base int) int {
	seconds := 0
	for i, unit := range []int{3600, 60, 1} {
		if value, err := strconv.Atoi(match[base+i]); err == nil {
			seconds += value * unit
		}
	}
	return seconds
}

const interruptHint = "esc to interrupt"

// Glifos del TUI, en escapes para no meter unicode crudo en el fuente
// (.claude/rules/no-unicode-in-code.md).
const bulletGlyph = "\u25cf"

var chromePrefixes = []string{
	"\u2500", // linea horizontal
	"\u2501", // linea horizontal gruesa
	"\u256d", // esquina superior izquierda
	"\u2570", // esquina inferior izquierda
	"\u276f", // chevron del prompt
	"\u23bf", // resultado de herramienta
	"\u2937", // continuacion
}

// boxRunes son los glifos con los que los agentes pintan tablas. No cortan la
// respuesta (la vertical U+2502 estaba en chromePrefixes y hacia que la voz se
// callara en la primera tabla, perdiendo todo lo que venia despues): las
// lineas que son solo marco se saltan y de las filas se lee el contenido.
var boxRunes = map[rune]bool{
	'\u2500': true, '\u2501': true, '\u2502': true, '\u2503': true,
	'\u250c': true, '\u250f': true, '\u2510': true, '\u2513': true,
	'\u2514': true, '\u2517': true, '\u2518': true, '\u251b': true,
	'\u251c': true, '\u2523': true, '\u2524': true, '\u252b': true,
	'\u252c': true, '\u2533': true, '\u2534': true, '\u253b': true,
	'\u253c': true, '\u254b': true,
}

// isBoxFrame indica que la linea es solo marco de tabla (bordes y espacios),
// sin nada que leer.
func isBoxFrame(line string) bool {
	seen := false
	for _, r := range line {
		switch {
		case boxRunes[r]:
			seen = true
		case r == ' ' || r == '\t':
		default:
			return false
		}
	}
	return seen
}

// stripBox quita los bordes verticales de una fila de tabla y deja las celdas
// separadas, para que la voz lea el contenido y no el marco.
func stripBox(line string) string {
	replaced := strings.Map(func(r rune) rune {
		if boxRunes[r] {
			return ' '
		}
		return r
	}, line)
	return strings.Join(strings.Fields(replaced), " ")
}

// hasBoxRune marca las filas de tabla (llevan bordes verticales entre celdas).
func hasBoxRune(line string) bool {
	for _, r := range line {
		if boxRunes[r] {
			return true
		}
	}
	return false
}

// urlPattern cubre lo que sueltan los agentes: enlaces con esquema, remotos
// git de tipo scp (git@host:ruta) y dominios pelados con ruta (github.com/x).
// La ultima alternativa pide un punto ANTES de la barra para no comerse rutas
// de fichero como docker-compose/develop/qa-deploy.sh.
var urlPattern = regexp.MustCompile(`(?i)\(?(?:(?:https?|ssh|ftp)://|git@|[\w-]+(?:\.[\w-]+)+/)[^\s)]*\)?`)

// stripURLs quita los enlaces del texto que se va a dictar. Se cambian por la
// palabra "enlace" en vez de borrarlos a secas: si el agente dice "revisa el
// PR aqui: <url>", quitar la URL dejaba la frase colgando.
func stripURLs(line string) string {
	cleaned := urlPattern.ReplaceAllStringFunc(line, func(match string) string {
		// La puntuacion final es de la frase, no del enlace: devolverla
		// mantiene los puntos con los que trimForSpeech corta sin partir una
		// oracion. El parentesis de cierre si se descarta, porque el de
		// apertura se fue con el enlace.
		core := strings.TrimRight(match, ".,;:!?)")
		return "enlace" + strings.ReplaceAll(match[len(core):], ")", "")
	})
	return strings.Join(strings.Fields(cleaned), " ")
}

// idPattern: hashes y numeros largos (md5, sha de commit, ids). Dictados son
// medio minuto de letras sueltas que nadie puede retener de oido.
var idPattern = regexp.MustCompile(`\b(?:[0-9a-fA-F]{7,}|[0-9]{7,}|[A-Za-z0-9_-]{20,})\b`)

// stripIDs borra esos identificadores en vez de sustituirlos por una palabra:
// "el md5 2988d4bb... en QA" se oye mejor como "el md5 en QA" que arrastrando
// un "un hash" en medio de la frase. Los hexadecimales piden al menos un
// digito para no comerse palabras normales de siete letras.
func stripIDs(line string) string {
	cleaned := idPattern.ReplaceAllStringFunc(line, func(match string) string {
		if strings.ContainsAny(match, "0123456789") {
			return ""
		}
		return match
	})
	return strings.Join(strings.Fields(cleaned), " ")
}

// ParseReply devuelve el ultimo mensaje del agente tal cual, tablas incluidas:
// es lo que muestra el panel. En el TUI cada respuesta arranca con una vineta
// (U+25CF); lo que sigue son sus lineas de continuacion hasta el spinner, un
// separador o la caja del prompt.
func ParseReply(screen string) string { return parseReply(screen, false) }

// ParseReplyForSpeech devuelve el mismo mensaje preparado para leerlo en voz
// alta: sin filas de tablas (dictadas son ruido, los titulos de columna salen
// pegados a las celdas) y sin URLs, que en voz son una ristra de caracteres
// sueltos. La prosa queda intacta.
func ParseReplyForSpeech(screen string) string { return parseReply(screen, true) }

func parseReply(screen string, forSpeech bool) string {
	lines := strings.Split(tmuxx.StripSGR(screen), "\n")

	start := -1
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), bulletGlyph) {
			start = i
		}
	}
	if start < 0 {
		return ""
	}

	var collected []string
	for _, line := range lines[start:] {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if isChrome(trimmed) {
			break
		}
		if isBoxFrame(trimmed) {
			continue
		}
		if forSpeech && hasBoxRune(trimmed) {
			continue
		}
		trimmed = strings.TrimPrefix(trimmed, bulletGlyph)
		trimmed = stripBox(trimmed)
		if forSpeech {
			trimmed = stripIDs(stripURLs(trimmed))
		}
		if trimmed == "" {
			continue
		}
		collected = append(collected, trimmed)
	}

	reply := strings.Join(collected, " ")
	return strings.Join(strings.Fields(reply), " ")
}

// isChrome reconoce el marco del TUI: separadores, spinner, barra de estado y
// la linea del prompt. Nada de eso es parte de la respuesta.
func isChrome(line string) bool {
	for _, prefix := range chromePrefixes {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	switch {
	case workingLine.MatchString(line), doneLine.MatchString(line):
		return true
	case strings.Contains(line, "auto mode on"), strings.Contains(line, "ctx:["):
		return true
	}
	return false
}

type screenInfo struct {
	Task       string
	Activity   string
	ElapsedSec int
	Working    bool
	CtxPct     int
}

func parseScreen(screen string) screenInfo {
	info := screenInfo{}
	if screen == "" {
		return info
	}

	for _, match := range promptLine.FindAllStringSubmatch(screen, -1) {
		text := strings.TrimSpace(match[1])
		if text != "" {
			info.Task = text
		}
	}
	if len(info.Task) > 160 {
		info.Task = info.Task[:160] + "..."
	}

	if match := ctxLine.FindStringSubmatch(screen); match != nil {
		info.CtxPct, _ = strconv.Atoi(match[1])
	}

	if match := workingLine.FindStringSubmatch(screen); match != nil {
		info.Working = true
		info.Activity = strings.TrimSpace(match[1])
		info.ElapsedSec = elapsedSeconds(match, 2)
		return info
	}
	if strings.Contains(screen, interruptHint) {
		info.Working = true
		info.Activity = "trabajando"
		return info
	}

	// Al terminar, el TUI reemplaza el spinner por "<verbo> for Ns". La misma
	// linea cuenta los comandos que quedaron en segundo plano ("1 shell still
	// running"): mientras los haya el agente NO termino, solo dejo de escribir.
	if match := doneLine.FindStringSubmatch(screen); match != nil {
		info.Activity = "listo"
		info.ElapsedSec = elapsedSeconds(match, 1)
		if strings.Contains(match[4], "still running") {
			info.Working = true
			info.Activity = "en segundo plano"
		}
	}
	return info
}
