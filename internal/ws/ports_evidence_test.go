package ws

import "testing"

// Varios servicios en la misma carpeta: cada puerto va al suyo, nunca cruzado.
func TestMatchEvidenceServiciosEnLaMismaCarpeta(t *testing.T) {
	root := "/w"
	defs := []ServiceDef{
		{Name: "api-sim", Dir: "back/testing", Cmd: "go run ./cmd/komerza-api-sim"},
		{Name: "siigo-sim", Dir: "back/testing", Cmd: "go run ./cmd/siigo-sim"},
		{Name: "mail-sim", Dir: "back/testing", Cmd: "go run ./cmd/mail-sim"},
		{Name: "backend", Dir: "back/central", Cmd: "MODE=server go run ./cmd"},
		{Name: "worker", Dir: "back/central", Cmd: "MODE=worker go run ./cmd"},
	}
	procs := []listeningProc{
		{PID: 1, CWD: "/w/back/testing", Ports: []int{8091}},
		{PID: 2, CWD: "/w/back/testing", Ports: []int{8095}},
		{PID: 3, CWD: "/w/back/testing", Ports: []int{8092}},
		{PID: 4, CWD: "/w/back/central", Ports: []int{8090}},
		{PID: 5, CWD: "/w/back/central", Ports: []int{9999}},
	}
	exes := map[int]string{1: "komerza-api-sim", 2: "siigo-sim", 3: "mail-sim", 4: "cmd", 5: "cmd"}
	exeOf := func(pid int) string { return exes[pid] }

	// Sin sesiones del panel: desempata el ejecutable; backend/worker (ambos
	// "cmd") quedan sin atribuir en vez de cruzarse.
	got := matchEvidence(root, defs, nil, procs, exeOf)
	want := map[string]int{"api-sim": 8091, "siigo-sim": 8095, "mail-sim": 8092}
	for name, port := range want {
		if ev := got[name]; len(ev.Ports) != 1 || ev.Ports[0] != port {
			t.Errorf("%s: puertos %v, quiero [%d]", name, ev.Ports, port)
		}
	}
	if _, ok := got["backend"]; ok {
		t.Errorf("backend ambiguo no debio atribuirse: %v", got["backend"])
	}

	// Con sesion del panel: el dueño del arbol de procesos gana.
	got = matchEvidence(root, defs, map[int]string{4: "backend"}, procs, exeOf)
	if ev := got["backend"]; len(ev.Ports) != 1 || ev.Ports[0] != 8090 {
		t.Errorf("backend: puertos %v, quiero [8090]", ev.Ports)
	}
	if ev, ok := got["worker"]; ok {
		t.Errorf("worker no escucha 8090: %v", ev)
	}
}
