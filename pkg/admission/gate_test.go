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
	}), dir)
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
