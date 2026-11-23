package vcmcp

// child: chrome-devtools-mcp corriendo detras del MCP de versecam. Se lanza
// al arrancar (su lista de herramientas hace falta en tools/list) pero no se
// conecta al navegador hasta la primera herramienta; antes de reenviar esa
// primera llamada se asegura el Chromium del worktree (browser.Ensure).

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"versecam/internal/browser"
)

type child struct {
	ws, worker string
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	writeMu    sync.Mutex

	mu       sync.Mutex
	nextID   int64
	pending  map[int64]chan rpcMsg
	toolList []json.RawMessage
	ready    chan struct{}

	ensureOnce sync.Once
	ensureErr  error
}

func startChild(ws, worker string, forward func(rpcMsg)) *child {
	npx, err := browser.FindNpx()
	if err != nil {
		fmt.Fprintln(os.Stderr, "versecam mcp: sin navegador:", err)
		return nil
	}
	cmd := exec.Command(npx, "-y", browser.MCPPackage,
		"--browserUrl", "http://127.0.0.1:"+strconv.Itoa(browser.Port(ws, worker)),
		"--no-usage-statistics", "--no-performance-crux")
	cmd.Env = append(os.Environ(), "PATH="+filepath.Dir(npx)+string(os.PathListSeparator)+os.Getenv("PATH"))
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil
	}
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "versecam mcp: chrome-devtools-mcp:", err)
		return nil
	}
	c := &child{ws: ws, worker: worker, cmd: cmd, stdin: stdin, pending: map[int64]chan rpcMsg{}, ready: make(chan struct{})}
	go c.readLoop(stdout, forward)
	go c.handshake()
	return c
}

func (c *child) handshake() {
	defer close(c.ready)
	_, err := c.request("initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "versecam", "version": serverVersion},
	}, 60*time.Second)
	if err != nil {
		fmt.Fprintln(os.Stderr, "versecam mcp: initialize navegador:", err.Message)
		return
	}
	c.send(rpcMsg{Method: "notifications/initialized"})
	res, err := c.request("tools/list", map[string]any{}, 30*time.Second)
	if err != nil {
		return
	}
	var list struct {
		Tools []json.RawMessage `json:"tools"`
	}
	if json.Unmarshal(res, &list) == nil {
		c.mu.Lock()
		c.toolList = list.Tools
		c.mu.Unlock()
	}
}

// tools espera el handshake (npx puede tardar la primera vez que descarga).
func (c *child) tools() []any {
	select {
	case <-c.ready:
	case <-time.After(90 * time.Second):
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]any, 0, len(c.toolList))
	for _, t := range c.toolList {
		out = append(out, t)
	}
	return out
}

// call reenvia una tools/call; el navegador se asegura en la primera.
func (c *child) call(name string, params json.RawMessage) (json.RawMessage, *rpcError) {
	<-c.ready
	c.ensureOnce.Do(func() { _, c.ensureErr = browser.Ensure(c.ws, c.worker) })
	if c.ensureErr != nil {
		raw, _ := json.Marshal(toolResult("no se pudo abrir el navegador del worktree: "+c.ensureErr.Error(), true))
		return raw, nil
	}
	var p any
	_ = json.Unmarshal(params, &p)
	return c.request("tools/call", p, 10*time.Minute)
}

func (c *child) request(method string, params any, timeout time.Duration) (json.RawMessage, *rpcError) {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan rpcMsg, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	raw, _ := json.Marshal(params)
	c.send(rpcMsg{ID: json.RawMessage(strconv.FormatInt(id, 10)), Method: method, Params: raw})
	select {
	case m := <-ch:
		if m.Error != nil {
			return nil, m.Error
		}
		return m.Result, nil
	case <-time.After(timeout):
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, &rpcError{Code: -32000, Message: method + ": el navegador no respondio"}
	}
}

func (c *child) send(m rpcMsg) {
	m.JSONRPC = "2.0"
	raw, _ := json.Marshal(m)
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, _ = c.stdin.Write(append(raw, '\n'))
}

func (c *child) readLoop(r io.Reader, forward func(rpcMsg)) {
	reader := bufio.NewReaderSize(r, 1<<20)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 1 {
			var m rpcMsg
			if json.Unmarshal(line, &m) == nil {
				c.route(m, forward)
			}
		}
		if err != nil {
			break
		}
	}
	c.mu.Lock()
	for id, ch := range c.pending {
		ch <- rpcMsg{Error: &rpcError{Code: -32000, Message: "chrome-devtools-mcp se cerro"}}
		delete(c.pending, id)
	}
	c.mu.Unlock()
}

func (c *child) route(m rpcMsg, forward func(rpcMsg)) {
	switch {
	case m.Method == "" && len(m.ID) > 0: // respuesta a una peticion nuestra
		id, _ := strconv.ParseInt(string(m.ID), 10, 64)
		c.mu.Lock()
		ch := c.pending[id]
		delete(c.pending, id)
		c.mu.Unlock()
		if ch != nil {
			ch <- m
		}
	case m.Method != "" && len(m.ID) > 0: // peticion del hijo al cliente
		if m.Method == "ping" {
			c.send(rpcMsg{ID: m.ID, Result: json.RawMessage(`{}`)})
			return
		}
		c.send(rpcMsg{ID: m.ID, Error: &rpcError{Code: -32601, Message: "no soportado"}})
	case m.Method != "": // notificacion: la ve el cliente (progreso, logs)
		if m.Method == "notifications/tools/list_changed" || m.Method == "notifications/message" || m.Method == "notifications/progress" {
			forward(m)
		}
	}
}

func (c *child) close() {
	_ = c.stdin.Close()
	done := make(chan struct{})
	go func() { _ = c.cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		_ = c.cmd.Process.Kill()
	}
}
