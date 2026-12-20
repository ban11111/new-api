package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSwitchPreservesStreamsAndRollsBack(t *testing.T) {
	finished := make(chan struct{})
	cancelled := make(chan struct{})
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/stream":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintln(w, "data: 1")
			w.(http.Flusher).Flush()
			select {
			case <-finished:
				fmt.Fprintln(w, "data: 2")
			case <-r.Context().Done():
			}
		case "/cancel":
			w.WriteHeader(200)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			close(cancelled)
		case "/socket":
			up := websocket.Upgrader{}
			conn, err := up.Upgrade(w, r, nil)
			if !assert.NoError(t, err) {
				return
			}
			defer conn.Close()
			typ, data, err := conn.ReadMessage()
			if err == nil {
				assert.NoError(t, conn.WriteMessage(typ, data))
			}
		default:
			fmt.Fprint(w, "old")
		}
	}))
	defer old.Close()
	next := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "new")
	}))
	defer next.Close()
	targets := map[string]string{"127.0.0.1:21000": old.Listener.Addr().String(), "127.0.0.1:21001": next.Listener.Addr().String()}
	g := &router{active: 21000, state: filepath.Join(t.TempDir(), "active"), inflight: map[int]int{}, transport: &http.Transport{
		DisableKeepAlives: true, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, targets[addr])
		},
	}}
	edge := httptest.NewServer(g)
	defer edge.Close()
	client := edge.Client()
	client.Timeout = 10 * time.Second
	ctl := func(path string, status int) string {
		w := httptest.NewRecorder()
		g.control(w, httptest.NewRequest("POST", path, nil))
		require.Equal(t, status, w.Code)
		return w.Body.String()
	}
	get := func() string {
		resp, err := client.Get(edge.URL)
		require.NoError(t, err)
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return string(b)
	}
	assert.Equal(t, "old", get())
	stream, err := client.Get(edge.URL + "/stream")
	require.NoError(t, err)
	defer stream.Body.Close()
	scan := bufio.NewScanner(stream.Body)
	require.True(t, scan.Scan())
	assert.Equal(t, "data: 1", scan.Text())
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(edge.URL, "http")+"/socket", nil)
	require.NoError(t, err)
	defer ws.Close()
	require.NoError(t, ws.SetReadDeadline(time.Now().Add(10*time.Second)))
	ctl("/switch?from=21000&to=21001", 409)
	ctl("/withdraw?from=21000", 200)
	req, err := http.NewRequest("GET", edge.URL+"/api/status", nil)
	require.NoError(t, err)
	req.Header.Set("X-Release-Probe", "readiness")
	probe, err := client.Do(req)
	require.NoError(t, err)
	probe.Body.Close()
	assert.Equal(t, 503, probe.StatusCode)
	assert.Equal(t, "old", get())
	assert.Contains(t, ctl("/switch?from=21000&to=21001", 200), "requests 21000 2")
	ctl("/restore?from=21000", 409)
	ctl("/restore?from=21001", 200)
	assert.Equal(t, "new", get())
	require.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte("ping")))
	_, reply, err := ws.ReadMessage()
	require.NoError(t, err)
	assert.Equal(t, "ping", string(reply))
	close(finished)
	require.True(t, scan.Scan())
	assert.Equal(t, "data: 2", scan.Text())
	ctl("/withdraw?from=21001", 200)
	ctl("/switch?from=21001&to=21000", 200)
	ctl("/restore?from=21000", 200)
	assert.Equal(t, "old", get())
	cancel, err := client.Get(edge.URL + "/cancel")
	require.NoError(t, err)
	cancel.Body.Close()
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("upstream request was not cancelled")
	}
}

func TestSharedBundlesStayAvailableAcrossVersions(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "static"), 0700))
	root, err := os.OpenRoot(filepath.Join(dir, "static"))
	require.NoError(t, err)
	defer root.Close()
	g := &router{assets: root}
	for _, name := range []string{"index.old.js", "index.new.js"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "static", name), []byte(name), 0600))
		w := httptest.NewRecorder()
		g.ServeHTTP(w, httptest.NewRequest("GET", "/static/"+name, nil))
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, name, w.Body.String())
	}
}
