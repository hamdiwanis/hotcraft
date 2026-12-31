package try

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestStopDownload(t *testing.T) {
	stop := errors.New("stop")
	ctx, cancel := context.WithCancelCause(context.Background())
	a, dir := serve(t, []byte("half"), "x/level"), t.TempDir()
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000")
		w.Write([]byte("half"))
		w.(http.Flusher).Flush()
		cancel(stop)
		<-r.Context().Done()
	}))
	defer s.Close()
	client, a.url = s.Client(), s.URL
	begun := time.Now()
	if err := a.get(ctx, dir, quiet); err == nil || time.Since(begun) > 3*time.Second {
		t.Errorf("got %v after %v", err, time.Since(begun))
	}
	if left, _ := os.ReadDir(dir); len(left) > 0 {
		t.Errorf("left %v", left)
	}
}

func TestStopGit(t *testing.T) {
	stop := errors.New("stop")
	p := program(t)
	p.source = "ext::sleep 1000"
	t.Setenv("GIT_ALLOW_PROTOCOL", "ext")
	ctx, cancel := context.WithCancelCause(context.Background())
	time.AfterFunc(300*time.Millisecond, func() { cancel(stop) })
	begun := time.Now()
	if _, err := p.Get(ctx, t.TempDir()+"/demo", quiet); err == nil || time.Since(begun) > 5*time.Second {
		t.Errorf("got %v after %v", err, time.Since(begun))
	}
}
