package ws

import (
	"encoding/json"
	"testing"
)

// Cada worker nuevo recibe el primer bloque de puertos libre, sin pisar a nadie.
func TestNextPortBaseToma_el_primer_bloque_libre(t *testing.T) {
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	if got := nextPortBase(map[string]json.RawMessage{}); got != PortBaseStart {
		t.Fatalf("vacio: %d", got)
	}
	entries := map[string]json.RawMessage{
		"a": raw(`{"port_base": 20000}`),
		"b": raw(`{"port_base": 20200}`),
		"c": raw(`{"port_base": 0}`),
		"d": raw(`{}`),
	}
	if got := nextPortBase(entries); got != 20100 {
		t.Fatalf("hueco: quiero 20100, obtuve %d", got)
	}
}
