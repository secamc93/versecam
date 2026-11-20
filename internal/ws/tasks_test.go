package ws

import (
	"testing"
	"time"
)

func mtimes(at map[string]time.Time) func(string) (time.Time, bool) {
	return func(id string) (time.Time, bool) {
		t, ok := at[id]
		return t, ok
	}
}

func TestPickSessionTrasClear(t *testing.T) {
	started := time.Date(2026, 11, 20, 8, 58, 52, 0, time.UTC)
	births := map[string]time.Time{
		"vieja": started.Add(time.Second),
		"nueva": started.Add(4 * time.Hour),
	}
	transcripts := mtimes(map[string]time.Time{
		"vieja": started.Add(4 * time.Hour),
		"nueva": started.Add(5 * time.Hour),
	})
	if got := pickSession(births, started, nil, transcripts); got != "nueva" {
		t.Fatalf("tras /clear se esperaba la sesion nueva, salio %q", got)
	}
}

func TestPickSessionSinClearConservaLaOriginal(t *testing.T) {
	started := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
	births := map[string]time.Time{"unica": started.Add(time.Second)}
	if got := pickSession(births, started, nil, mtimes(nil)); got != "unica" {
		t.Fatalf("sin transcript debe quedar la regla original, salio %q", got)
	}
}

func TestPickSessionNoRobaLaDeOtroProceso(t *testing.T) {
	mine := time.Date(2026, 11, 20, 8, 58, 52, 0, time.UTC)
	other := mine.Add(2 * time.Hour)
	births := map[string]time.Time{
		"mia":  mine.Add(time.Second),
		"otra": other.Add(time.Second),
	}
	// El transcript del otro es mas reciente y existe en el mismo config.
	transcripts := mtimes(map[string]time.Time{
		"mia":  mine.Add(3 * time.Hour),
		"otra": mine.Add(4 * time.Hour),
	})
	claimedByOther := map[string]bool{bornSession(births, other): true}
	if got := pickSession(births, mine, claimedByOther, transcripts); got != "mia" {
		t.Fatalf("proceso viejo: se esperaba su propia sesion, salio %q", got)
	}
	claimedByMine := map[string]bool{bornSession(births, mine): true}
	if got := pickSession(births, other, claimedByMine, transcripts); got != "otra" {
		t.Fatalf("proceso nuevo: se esperaba su propia sesion, salio %q", got)
	}
}

func TestPickSessionIgnoraSesionesAnterioresAlArranque(t *testing.T) {
	started := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	births := map[string]time.Time{
		"previa": started.Add(-time.Hour),
		"propia": started.Add(time.Second),
	}
	transcripts := mtimes(map[string]time.Time{
		"previa": started.Add(time.Hour),
		"propia": started.Add(time.Minute),
	})
	if got := pickSession(births, started, nil, transcripts); got != "propia" {
		t.Fatalf("una sesion anterior al arranque no es del proceso, salio %q", got)
	}
}
