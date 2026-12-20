// Package admission tracks the lifetime of HTTP handlers, including upgraded
// connections, independently of whether the downstream proxy has disconnected.
package admission

import (
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type gate struct {
	next    http.Handler
	mu      sync.Mutex
	running int
	retired bool
}

func (g *gate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	if g.retired {
		g.mu.Unlock()
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	g.running++
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		g.running--
		g.mu.Unlock()
	}()
	g.next.ServeHTTP(w, r)
}

// retire only seals an idle generation. The caller must also verify ingress
// isolation, background ownership and the identity of the running container.
func (g *gate) retire(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/retire" {
		w.WriteHeader(404)
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.running != 0 {
		w.WriteHeader(http.StatusConflict)
		return
	}
	g.retired = true
	w.WriteHeader(http.StatusNoContent)
}

// Wrap adds a private control socket in a fresh per-container directory.
// Do not unlink an existing socket: another generation could still own it.
func Wrap(next http.Handler, dir string) (http.Handler, func() error, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return nil, nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, nil, errors.New("admission directory must be private")
	}
	l, err := net.Listen("unix", filepath.Join(dir, "admission.sock"))
	if err != nil {
		return nil, nil, err
	}
	g := &gate{next: next}
	srv := &http.Server{Handler: http.HandlerFunc(g.retire), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(l) }()
	return g, srv.Close, nil
}
