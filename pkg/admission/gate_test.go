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
	public, stop, err := Wrap(http.NotFoundHandler(), dir, func() error { close(started); <-finish; return nil })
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
}
