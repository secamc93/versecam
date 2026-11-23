package ws

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"versecam/internal/config"
)

// Sin manifiesto el worker debe nacer dentro del proyecto (workers/<name>),
// excluido del git del principal, y no en una carpeta hermana.
func TestCreateWorktreeSinManifiestoQuedaDentroDelProyecto(t *testing.T) {
	root := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("init", "-q", "-b", "main")
	run("commit", "-q", "--allow-empty", "-m", "init")

	prev := [3]string{config.PrincipalDir, config.WorkersDir, config.ManifestPath}
	t.Cleanup(func() { config.PrincipalDir, config.WorkersDir, config.ManifestPath = prev[0], prev[1], prev[2] })
	config.PrincipalDir, config.WorkersDir, config.ManifestPath = root, filepath.Join(root, "workers"), ""

	if err := CreateWorktreeOnBranch("demo", nil, "fase-1/demo"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "workers", "demo", ".git")); err != nil {
		t.Fatalf("el worktree no quedo en workers/demo: %v", err)
	}
	if _, err := os.Stat(root + "-workers"); err == nil {
		t.Fatal("se creo la carpeta hermana -workers")
	}
	cmd := exec.Command("git", "status", "--porcelain")
	cmd.Dir = root
	out, _ := cmd.Output()
	if strings.Contains(string(out), "workers") {
		t.Fatalf("workers/ aparece como cambio del principal: %s", out)
	}
	// Idempotente: una segunda creacion no duplica la linea de exclude.
	if err := CreateWorktreeOnBranch("otro", nil, ""); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(root, ".git", "info", "exclude"))
	if n := strings.Count(string(raw), "/workers/"); n != 1 {
		t.Fatalf("exclude tiene %d lineas /workers/", n)
	}
}
