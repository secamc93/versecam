package ws

// GitHub Actions del worker: la ultima corrida de CADA workflow, con su rama,
// su commit y como termino, mas la ultima release del repo. Es la pregunta que
// uno va a responder a la pestaña de Actions ("que hay desplegado y de que
// commit"), respondida sin salir del panel.
//
// gh se ejecuta DENTRO del repo para que resuelva el remoto por su cuenta: el
// nombre del repo en GitHub no tiene por que ser el de la carpeta, y asi
// tampoco hace falta que el workspace declare github_org.

import (
	"encoding/json"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"versecam/internal/config"
	"versecam/internal/execx"
)

type WorkflowRun struct {
	Repo       string `json:"repo"`
	Workflow   string `json:"workflow"`
	Status     string `json:"status"`               // queued, in_progress, completed
	Conclusion string `json:"conclusion,omitempty"` // success, failure, cancelled...
	Branch     string `json:"branch"`
	SHA        string `json:"sha"`
	Title      string `json:"title"`
	Event      string `json:"event"`
	Number     int    `json:"number"`
	URL        string `json:"url"`
	At         int64  `json:"at"` // unix del arranque
}

type RepoRelease struct {
	Repo string `json:"repo"`
	Tag  string `json:"tag"`
	At   int64  `json:"at"`
}

type ActionsView struct {
	Runs     []WorkflowRun `json:"runs"`
	Releases []RepoRelease `json:"releases,omitempty"`
}

type actionsEntry struct {
	view  ActionsView
	saved time.Time
	ttl   time.Duration
}

var (
	actionsMu    sync.Mutex
	actionsCache = map[string]actionsEntry{}
)

const (
	actionsTTL = 3 * time.Minute
	// Con un deploy en curso el cache se acorta: el estado cambia en minutos y
	// mirar un despliegue congelado no sirve de nada.
	actionsLiveTTL = 20 * time.Second
)

// Actions devuelve el estado de los workflows del worker. Cachea como los PRs:
// cada consulta sale a la red y el panel refresca seguido. force lo salta.
func Actions(worker string, force bool) ActionsView {
	actionsMu.Lock()
	if entry, ok := actionsCache[worker]; ok && !force && time.Since(entry.saved) < entry.ttl {
		actionsMu.Unlock()
		return entry.view
	}
	actionsMu.Unlock()

	view := ActionsView{Runs: []WorkflowRun{}}
	entries, err := AllEntries()
	if err != nil {
		return view
	}
	entry, ok := entries[worker]
	if !ok {
		return view
	}
	base := repoRoot(worker, entry)

	for _, project := range entry.Projects {
		dir := filepath.Join(base, project.Name)
		name := project.Name
		if project.Name == "." {
			dir, name = base, filepath.Base(base)
		}
		view.Runs = append(view.Runs, latestRunPerWorkflow(dir, name)...)
		if release, ok := latestRelease(dir, name); ok {
			view.Releases = append(view.Releases, release)
		}
	}
	sort.Slice(view.Runs, func(i, j int) bool {
		if view.Runs[i].Repo != view.Runs[j].Repo {
			return view.Runs[i].Repo < view.Runs[j].Repo
		}
		return view.Runs[i].At > view.Runs[j].At
	})

	ttl := actionsTTL
	for _, run := range view.Runs {
		if run.Status != "completed" {
			ttl = actionsLiveTTL
			break
		}
	}
	actionsMu.Lock()
	actionsCache[worker] = actionsEntry{view: view, saved: time.Now(), ttl: ttl}
	actionsMu.Unlock()
	return view
}

type ghRun struct {
	Conclusion   string `json:"conclusion"`
	CreatedAt    string `json:"createdAt"`
	DisplayTitle string `json:"displayTitle"`
	Event        string `json:"event"`
	HeadBranch   string `json:"headBranch"`
	HeadSHA      string `json:"headSha"`
	Number       int    `json:"number"`
	Status       string `json:"status"`
	URL          string `json:"url"`
	WorkflowName string `json:"workflowName"`
}

// latestRunPerWorkflow se queda con la corrida MAS RECIENTE de cada workflow:
// el historial completo esta en GitHub; aqui la pregunta es en que quedo cada
// uno.
func latestRunPerWorkflow(dir, repo string) []WorkflowRun {
	raw, err := execx.RunTimeout(30*time.Second, dir, "gh", "run", "list", "--limit", "40",
		"--json", "conclusion,createdAt,displayTitle,event,headBranch,headSha,number,status,url,workflowName")
	if err != nil {
		return nil
	}
	var parsed []ghRun
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []WorkflowRun
	for _, run := range parsed {
		if seen[run.WorkflowName] {
			continue // gh las devuelve de la mas nueva a la mas vieja
		}
		seen[run.WorkflowName] = true
		at := int64(0)
		if parsedAt, err := time.Parse(time.RFC3339, run.CreatedAt); err == nil {
			at = parsedAt.Unix()
		}
		sha := run.HeadSHA
		if len(sha) > 7 {
			sha = sha[:7]
		}
		out = append(out, WorkflowRun{
			Repo: repo, Workflow: run.WorkflowName, Status: run.Status,
			Conclusion: run.Conclusion, Branch: run.HeadBranch, SHA: sha,
			Title: run.DisplayTitle, Event: run.Event, Number: run.Number,
			URL: run.URL, At: at,
		})
	}
	return out
}

type ghRelease struct {
	TagName     string `json:"tagName"`
	PublishedAt string `json:"publishedAt"`
}

// latestRelease responde "que version hay publicada". Muchos repos no usan
// releases: la ausencia no es un error.
func latestRelease(dir, repo string) (RepoRelease, bool) {
	raw, err := execx.RunTimeout(25*time.Second, dir, "gh", "release", "list",
		"--limit", "1", "--json", "tagName,publishedAt")
	if err != nil {
		return RepoRelease{}, false
	}
	var parsed []ghRelease
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil || len(parsed) == 0 {
		return RepoRelease{}, false
	}
	at := int64(0)
	if parsedAt, err := time.Parse(time.RFC3339, parsed[0].PublishedAt); err == nil {
		at = parsedAt.Unix()
	}
	return RepoRelease{Repo: repo, Tag: parsed[0].TagName, At: at}, true
}

// ActionsEnabled: sin gh autenticado no hay nada que consultar, y conviene
// decirlo en vez de mostrar una seccion vacia.
func ActionsEnabled() bool {
	_, err := execx.RunTimeout(10*time.Second, config.WSRoot, "gh", "auth", "status")
	return err == nil
}
