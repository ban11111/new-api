// generation-router is a host-local hop behind trusted Caddy listeners.
// Its control socket and state directory must be private to the deployer.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"

	"sync"
	"syscall"
	"time"
)

type router struct {
	assets    *os.Root
	mu        sync.Mutex
	active    int
	withdrawn bool
	inflight  map[int]int
	state     string
	transport http.RoundTripper
	probe     string
	hits      int
}

func (g *router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Both hosts publish immutable bundles before the first traffic change.
	// Never expose directory listings or follow paths outside the asset root.
	if g.assets != nil && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		if name, ok := strings.CutPrefix(r.URL.Path, "/static/"); ok && fs.ValidPath(name) {
			if f, err := g.assets.Open(name); err == nil {
				defer f.Close()
				if info, err := f.Stat(); err == nil && info.Mode().IsRegular() {
					http.ServeContent(w, r, info.Name(), info.ModTime(), f)
					return
				}
			}
		}
	}
	g.mu.Lock()
	port := g.active
	// Only configured active checks carry this header. Continue serving
	// ordinary requests until both independent Caddy health checks converge.
	if g.withdrawn && r.URL.Path == "/api/status" && r.Header.Get("X-Release-Probe") == "readiness" {
		g.mu.Unlock()
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if g.probe != "" && r.URL.Path == "/api/status" && r.URL.RawQuery == "probe="+g.probe {
		g.hits++
	}
	g.inflight[port]++
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		g.inflight[port]--
		if g.inflight[port] == 0 {
			delete(g.inflight, port)
		}
		g.mu.Unlock()
	}()
	proxy := httputil.ReverseProxy{
		Transport: g.transport,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL.Scheme = "http"
			p.Out.URL.Host = "127.0.0.1:" + strconv.Itoa(port)
			p.Out.Host = p.In.Host
			p.Out.Header.Del("X-Release-Probe")
			for _, key := range []string{"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto"} {
				if values, ok := p.In.Header[key]; ok {
					p.Out.Header[key] = values
				}
			}
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) { w.WriteHeader(http.StatusBadGateway) },
	}
	proxy.ServeHTTP(w, r)
}

// Atomic publication and admission share one lock. Once the control response
// confirms a change, no new request can increment the previous generation.
func (g *router) control(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	switch r.Method + " " + r.URL.Path {
	case "GET /status":
	case "POST /probe":
		tag := r.URL.Query().Get("tag")
		if len(tag) != 32 {
			w.WriteHeader(400)
			return
		}
		g.probe, g.hits = tag, 0
	case "POST /withdraw", "POST /restore", "POST /switch":
		if r.URL.Query().Get("from") != strconv.Itoa(g.active) {
			w.WriteHeader(409)
			return
		}
		next := g.active
		withdrawn := r.URL.Path != "/restore"
		if r.URL.Path == "/switch" {
			port, err := strconv.Atoi(r.URL.Query().Get("to"))
			if err != nil || port < 20000 || port > 29999 || !g.withdrawn {
				w.WriteHeader(409)
				return
			}
			next = port
		}
		if err := save(g.state, next, withdrawn); err != nil {
			w.WriteHeader(500)
			return
		}
		g.active, g.withdrawn = next, withdrawn
	default:
		w.WriteHeader(404)
		return
	}
	fmt.Fprintf(w, "active %d\nwithdrawn %t\n", g.active, g.withdrawn)
	if g.probe != "" {
		fmt.Fprintf(w, "probe %s %d\n", g.probe, g.hits)
	}
	for port, n := range g.inflight {
		fmt.Fprintf(w, "requests %d %d\n", port, n)
	}
}

func save(path string, port int, withdrawn bool) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".active-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = fmt.Fprintf(f, "%d %t\n", port, withdrawn)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func main() {
	dir := flag.String("state", "/var/lib/generation-router", "private state directory")
	listen := flag.String("listen", "127.0.0.1:19333", "loopback TCP listener")
	initial := flag.Int("initial", 0, "initial application port, 20000-29999")
	flag.Parse()
	if host, _, err := net.SplitHostPort(*listen); err != nil || host != "127.0.0.1" {
		log.Fatal("loopback only")
	}
	info, err := os.Stat(*dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		log.Fatal("private state directory required")
	}
	lock, err := os.OpenFile(filepath.Join(*dir, "lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil || syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		log.Fatal("cannot lock state")
	}
	defer lock.Close()
	g := &router{state: filepath.Join(*dir, "active"), inflight: make(map[int]int), transport: &http.Transport{
		DisableKeepAlives: true, DisableCompression: true, DialContext: (&net.Dialer{Timeout: 2 * time.Second}).DialContext,
	}}
	assets := filepath.Join(*dir, "static")
	if err := os.MkdirAll(assets, 0700); err != nil {
		log.Fatal(err)
	}
	g.assets, err = os.OpenRoot(assets)
	if err != nil {
		log.Fatal(err)
	}
	defer g.assets.Close()
	data, err := os.ReadFile(g.state)
	if errors.Is(err, os.ErrNotExist) && *initial >= 20000 && *initial <= 29999 {
		g.active = *initial
		err = save(g.state, g.active, false)
	} else if err == nil {
		_, err = fmt.Sscan(string(data), &g.active, &g.withdrawn)
	}
	if err != nil || g.active < 20000 || g.active > 29999 {
		log.Fatal("invalid or missing initial generation")
	}
	socket := filepath.Join(*dir, "control.sock")
	if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Fatal(err)
	}
	admin, err := net.Listen("unix", socket)
	if err != nil {
		log.Fatal(err)
	}
	listener, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatal(err)
	}
	server := &http.Server{Handler: g, ReadHeaderTimeout: 15 * time.Second, ErrorLog: log.New(io.Discard, "", 0)}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	done := make(chan struct{})
	go func() {
		<-stop
		if err := server.Shutdown(context.Background()); err != nil {
			log.Print(err)
		}
		close(done)
	}()
	go func() {
		c := &http.Server{Handler: http.HandlerFunc(g.control), ReadHeaderTimeout: 5 * time.Second}
		if err := c.Serve(admin); err != nil {
			log.Print(err)
		}
	}()
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	<-done
	for {
		g.mu.Lock()
		idle := len(g.inflight) == 0
		g.mu.Unlock()
		if idle {
			return
		}
		time.Sleep(time.Second)
	}
}
