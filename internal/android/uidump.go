package android

import (
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

// uiNode es un nodo del XML de `uiautomator dump`.
type uiNode struct {
	Text      string   `xml:"text,attr"`
	ID        string   `xml:"resource-id,attr"`
	Class     string   `xml:"class,attr"`
	Desc      string   `xml:"content-desc,attr"`
	Clickable string   `xml:"clickable,attr"`
	LongClick string   `xml:"long-clickable,attr"`
	Scroll    string   `xml:"scrollable,attr"`
	Checkable string   `xml:"checkable,attr"`
	Checked   string   `xml:"checked,attr"`
	Enabled   string   `xml:"enabled,attr"`
	Focused   string   `xml:"focused,attr"`
	Selected  string   `xml:"selected,attr"`
	Password  string   `xml:"password,attr"`
	Bounds    string   `xml:"bounds,attr"`
	Nodes     []uiNode `xml:"node"`
}

var boundsRe = regexp.MustCompile(`^\[(-?\d+),(-?\d+)\]\[(-?\d+),(-?\d+)\]$`)

// parseBounds: "[x1,y1][x2,y2]" -> esquinas.
func parseBounds(s string) (x1, y1, x2, y2 int, ok bool) {
	m := boundsRe.FindStringSubmatch(s)
	if m == nil {
		return 0, 0, 0, 0, false
	}
	v := make([]int, 4)
	for i := range v {
		v[i], _ = strconv.Atoi(m[i+1])
	}
	return v[0], v[1], v[2], v[3], true
}

// FormatUIDump convierte el XML de uiautomator en un arbol compacto para el
// agente: solo los nodos con texto, descripcion, id o alguna accion
// (clic, scroll, editable), con sus limites y el centro donde tocar.
// Los nodos sin nada propio no ocupan linea y sus hijos suben de nivel.
func FormatUIDump(raw []byte) (string, error) {
	dec := xml.NewDecoder(strings.NewReader(string(raw)))
	var root struct {
		Rotation string   `xml:"rotation,attr"`
		Nodes    []uiNode `xml:"node"`
	}
	// El dump puede traer basura antes del XML (avisos de uiautomator).
	if i := strings.Index(string(raw), "<?xml"); i > 0 {
		dec = xml.NewDecoder(strings.NewReader(string(raw[i:])))
	} else if i < 0 {
		if j := strings.Index(string(raw), "<hierarchy"); j >= 0 {
			dec = xml.NewDecoder(strings.NewReader(string(raw[j:])))
		}
	}
	if err := dec.Decode(&root); err != nil && err != io.EOF {
		return "", fmt.Errorf("dump de uiautomator ilegible: %w", err)
	}
	var b strings.Builder
	if root.Rotation != "" && root.Rotation != "0" {
		fmt.Fprintf(&b, "(rotacion %s)\n", root.Rotation)
	}
	count := 0
	var walk func(n uiNode, depth int)
	walk = func(n uiNode, depth int) {
		if line, ok := nodeLine(n); ok {
			b.WriteString(strings.Repeat("  ", depth))
			b.WriteString(line)
			b.WriteByte('\n')
			count++
			depth++
		}
		for _, c := range n.Nodes {
			walk(c, depth)
		}
	}
	for _, n := range root.Nodes {
		walk(n, 0)
	}
	if count == 0 {
		b.WriteString("(sin elementos con texto ni acciones en pantalla)\n")
	}
	return b.String(), nil
}

func nodeLine(n uiNode) (string, bool) {
	cls := n.Class
	if i := strings.LastIndex(cls, "."); i >= 0 {
		cls = cls[i+1:]
	}
	editable := strings.Contains(n.Class, "EditText")
	var flags []string
	if n.Clickable == "true" {
		flags = append(flags, "clic")
	}
	if n.LongClick == "true" {
		flags = append(flags, "clic-largo")
	}
	if n.Scroll == "true" {
		flags = append(flags, "scroll")
	}
	if editable {
		flags = append(flags, "editable")
	}
	if n.Checkable == "true" {
		if n.Checked == "true" {
			flags = append(flags, "marcado")
		} else {
			flags = append(flags, "sin-marcar")
		}
	}
	if n.Focused == "true" {
		flags = append(flags, "foco")
	}
	if n.Selected == "true" {
		flags = append(flags, "seleccionado")
	}
	if n.Enabled == "false" {
		flags = append(flags, "deshabilitado")
	}
	if n.Password == "true" {
		flags = append(flags, "clave")
	}
	id := n.ID
	if i := strings.Index(id, ":id/"); i >= 0 {
		id = id[i+4:]
	}
	if n.Text == "" && n.Desc == "" && len(flags) == 0 && (id == "" || layoutClasses[cls]) {
		return "", false // contenedor sin nada propio: no ocupa linea
	}
	var parts []string
	parts = append(parts, cls)
	if n.Text != "" {
		parts = append(parts, strconv.Quote(n.Text))
	}
	if n.Desc != "" && n.Desc != n.Text {
		parts = append(parts, "desc="+strconv.Quote(n.Desc))
	}
	if id != "" {
		parts = append(parts, "id="+id)
	}
	if x1, y1, x2, y2, ok := parseBounds(n.Bounds); ok {
		parts = append(parts, fmt.Sprintf("%s centro=(%d,%d)", n.Bounds, (x1+x2)/2, (y1+y2)/2))
	}
	if len(flags) > 0 {
		parts = append(parts, "["+strings.Join(flags, ",")+"]")
	}
	return "- " + strings.Join(parts, " "), true
}

// layoutClasses: contenedores que solo con un id no le dicen nada al agente.
var layoutClasses = map[string]bool{
	"FrameLayout": true, "LinearLayout": true, "RelativeLayout": true, "ViewGroup": true,
	"View": true, "ConstraintLayout": true, "CoordinatorLayout": true, "ComposeView": true,
}
