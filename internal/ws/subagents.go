package ws

// Los subagentes de Claude Code tampoco se leen de la pantalla. Junto al
// transcript de la sesion (<id>.jsonl) el CLI crea <id>/subagents/ con dos
// archivos por subagente:
//
//	agent-<agentId>.meta.json  tipo, descripcion, profundidad y "finished"
//	agent-<agentId>.jsonl      su propio transcript, que crece mientras trabaja
//
// El meta dice si termino; el mtime del jsonl dice si sigue vivo de verdad (un
// claude que murio a mitad deja metas sin "finished" para siempre), y la cola
// del jsonl dice que herramienta esta usando ahora.

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type Subagent struct {
	ID          string `json:"id"`
	Type        string `json:"type"`        // general-purpose, Explore, Plan...
	Description string `json:"description"` // lo que le pidio el agente padre
	Parent      string `json:"parent,omitempty"`
	Depth       int    `json:"depth"`
	Running     bool   `json:"running"`
	Tool        string `json:"tool,omitempty"` // ultima herramienta que uso
	IdleSec     int    `json:"idle_sec"`       // segundos desde que escribio
	AgeSec      int    `json:"age_sec"`        // segundos desde que nacio
}

const (
	// Sin escribir en su transcript por mas de esto, un subagente sin
	// "finished" se da por muerto (sesion cerrada, claude matado).
	subagentStale = 10 * time.Minute
	// Los terminados se siguen mostrando un rato: la vista animada los
	// despide en vez de hacerlos desaparecer de golpe.
	subagentLinger = 45 * time.Second
)

type subMeta struct {
	AgentType     string `json:"agentType"`
	Description   string `json:"description"`
	SpawnDepth    int    `json:"spawnDepth"`
	ParentAgentID string `json:"parentAgentId"`
	Finished      bool   `json:"finished"`
}

type subCacheEntry struct {
	at   time.Time
	list []Subagent
}

var (
	subCacheMu sync.Mutex
	subCache   = map[string]subCacheEntry{} // por directorio subagents/
)

// SessionSubagents devuelve los subagentes vivos (y los recien terminados)
// del agente que corre en la sesion tmux.
func SessionSubagents(sess string) []Subagent {
	path := transcriptCached("sess:"+sess, func() string { return transcriptFor(sess) })
	if path == "" {
		return nil
	}
	return subagentsIn(filepath.Join(strings.TrimSuffix(path, ".jsonl"), "subagents"))
}

func subagentsIn(dir string) []Subagent {
	subCacheMu.Lock()
	if entry, ok := subCache[dir]; ok && time.Since(entry.at) < 2*time.Second {
		subCacheMu.Unlock()
		return entry.list
	}
	subCacheMu.Unlock()

	list := scanSubagents(dir)

	subCacheMu.Lock()
	subCache[dir] = subCacheEntry{at: time.Now(), list: list}
	subCacheMu.Unlock()
	return list
}

func scanSubagents(dir string) []Subagent {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	now := time.Now()
	var out []Subagent
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".meta.json") {
			continue
		}
		id := strings.TrimSuffix(strings.TrimPrefix(name, "agent-"), ".meta.json")
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		var meta subMeta
		if json.Unmarshal(raw, &meta) != nil {
			continue
		}
		logPath := filepath.Join(dir, "agent-"+id+".jsonl")
		info, err := os.Stat(logPath)
		if err != nil {
			continue
		}
		idle := now.Sub(info.ModTime())
		running := !meta.Finished && idle < subagentStale
		if !running && idle > subagentLinger {
			continue
		}
		born := info.ModTime()
		if metaInfo, err := entry.Info(); err == nil {
			born = metaInfo.ModTime()
		}
		sub := Subagent{
			ID:          id,
			Type:        meta.AgentType,
			Description: meta.Description,
			Parent:      meta.ParentAgentID,
			Depth:       meta.SpawnDepth,
			Running:     running,
			IdleSec:     int(idle.Seconds()),
			AgeSec:      int(now.Sub(born).Seconds()),
		}
		if running {
			sub.Tool = lastToolUse(logPath)
		}
		out = append(out, sub)
	}
	// Orden estable: la vista ubica a cada uno en su lugar por indice.
	sort.Slice(out, func(i, j int) bool {
		if out[i].AgeSec != out[j].AgeSec {
			return out[i].AgeSec > out[j].AgeSec
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// lastToolUse lee solo la cola del transcript del subagente y devuelve el
// nombre de la ultima herramienta que llamo.
func lastToolUse(path string) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return ""
	}
	const tail = 64 * 1024
	start := info.Size() - tail
	if start < 0 {
		start = 0
	}
	if _, err := file.Seek(start, io.SeekStart); err != nil {
		return ""
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return ""
	}
	lines := bytes.Split(data, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		line := lines[i]
		if !bytes.Contains(line, []byte(`"tool_use"`)) {
			continue
		}
		var entry struct {
			Message struct {
				Content []struct {
					Type string `json:"type"`
					Name string `json:"name"`
				} `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &entry) != nil {
			continue // la primera linea puede venir cortada por el Seek
		}
		for j := len(entry.Message.Content) - 1; j >= 0; j-- {
			if item := entry.Message.Content[j]; item.Type == "tool_use" {
				return item.Name
			}
		}
	}
	return ""
}
