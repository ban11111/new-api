package admission

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRetireExcludesNewRequestsOnlyAfterHandlerReturns(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "admission-")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	started := make(chan struct{})
	finish := make(chan struct{})
	handler, closeControl, err := Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-finish
		w.WriteHeader(201)
	}), dir, nil)
	require.NoError(t, err)
	defer closeControl()
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(dir, "admission.sock"))
	}}}
	defer client.CloseIdleConnections()
	code := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
		code <- w.Code
	}()
	<-started
	resp, err := client.Post("http://localhost/retire", "", nil)
	close(finish)
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, 409, resp.StatusCode)
	assert.Equal(t, 201, <-code)
	resp, err = client.Post("http://localhost/retire", "", nil)
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, 204, resp.StatusCode)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	assert.Equal(t, 503, w.Code)
}

func TestScheduleProtectedDuringRetirement(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "schedule-")
	require.NoError(t, err)
	defer os.RemoveAll(dir)
	started, finish := make(chan struct{}), make(chan struct{})
	public, stop, err := Wrap(http.NotFoundHandler(), dir, func() error { close(started); <-finish; return nil }, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(201) })
	require.NoError(t, err)
	defer stop()
	rec := httptest.NewRecorder()
	public.ServeHTTP(rec, httptest.NewRequest("POST", "/upstream", nil))
	require.Equal(t, 404, rec.Code)
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(dir, "admission.sock"))
	}}}
	defer client.CloseIdleConnections()
	post := func(path string) int {
		resp, err := client.Post("http://localhost/"+path, "", nil)
		if err != nil {
			t.Error(err)
			return 0
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	rec = httptest.NewRecorder()
	public.ServeHTTP(rec, httptest.NewRequest("POST", "/backup-channel", nil))
	require.Equal(t, 404, rec.Code)
	require.Equal(t, 201, post("backup-channel"))
	result := make(chan int, 1)
	go func() { result <- post("upstream") }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("schedule did not start")
	}
	assert.Equal(t, 409, post("retire"))
	close(finish)
	require.Equal(t, 204, <-result)
	require.Equal(t, 204, post("retire"))
	assert.Equal(t, 503, post("upstream"))
	assert.Equal(t, 503, post("backup-channel"))
}

func TestMaintenanceCanAbortWithoutRetiringOrInterruptingHandlers(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "admission-")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	started, finish := make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-finish:
		default:
			close(finish)
		}
	}()
	h, stop, err := Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/stream" {
			close(started)
			<-finish
		}
		w.WriteHeader(201)
	}), dir, func() error { return nil })
	require.NoError(t, err)
	defer stop()
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(dir, "admission.sock"))
	}}}
	defer client.CloseIdleConnections()
	post := func(path, id string) int {
		req, err := http.NewRequest(http.MethodPost, "http://localhost/"+path, nil)
		require.NoError(t, err)
		req.Header.Set("X-Maintenance-ID", id)
		resp, err := client.Do(req)
		require.NoError(t, err)
		resp.Body.Close()
		return resp.StatusCode
	}
	request := func(path string) int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", path, nil))
		return w.Code
	}
	const id = "11111111111111111111111111111111"
	const other = "22222222222222222222222222222222"
	result := make(chan int, 1)
	go func() { result <- request("/stream") }()
	<-started
	require.Equal(t, 400, post("pause", ""))
	require.Equal(t, 409, post("paused", id))
	require.Equal(t, 202, post("pause", id))
	assert.Equal(t, 503, request("/"))
	assert.Equal(t, 503, post("upstream", id))
	assert.Equal(t, 409, post("resume", other))
	assert.Equal(t, 202, post("paused", id))
	close(finish)
	assert.Equal(t, 201, <-result)
	require.Equal(t, 204, post("paused", id))
	assert.Equal(t, 409, post("retire", id))
	assert.Equal(t, 409, post("pause", other))
	require.Equal(t, 204, post("resume", id))
	assert.Equal(t, 201, request("/pause"))
	assert.Equal(t, 204, post("upstream", id))
	require.Equal(t, 204, post("retire", id))
	assert.Equal(t, 409, post("resume", id))
	assert.Equal(t, 409, post("pause", id))
	assert.Equal(t, 503, request("/"))
}
