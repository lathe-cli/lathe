package runtime

import (
	"bytes"
	"crypto/sha256"
	"hash"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lathe-cli/lathe/internal/testutil"
)

func hashBinaryPayload(n int) []byte {
	h := sha256.New()
	_ = writeBinaryPayload(h, 0, n)
	return h.Sum(nil)
}

type hashingObservedWriter struct {
	observedWriter
	sum hash.Hash
}

func (w *hashingObservedWriter) Write(p []byte) (int, error) {
	n, err := w.observedWriter.Write(p)
	_, _ = w.sum.Write(p[:n])
	return n, err
}

func pausedBinaryResponse(started chan<- struct{}, release <-chan struct{}) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		if err := writeBinaryPayload(w, 0, binaryFirstBytes); err != nil {
			return
		}
		w.(http.Flusher).Flush()
		close(started)
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		_ = writeBinaryPayload(w, binaryFirstBytes, binaryTotalBytes)
	}
}

func TestBuild_BinaryFileStreamsBeforeCompletion(t *testing.T) {
	isolateRuntime(t)
	dir := t.TempDir()
	outPath := filepath.Join(dir, "out.pdf")
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	started := make(chan struct{})
	srv, requests := countRequests(pausedBinaryResponse(started, release))
	defer srv.Close()

	errCh := startPausedDownload(t, srv.URL, outPath, started, io.Discard)

	deadline := time.Now().Add(2 * time.Second)
	sawPart := false
	for time.Now().Before(deadline) && !sawPart {
		for _, name := range dirNames(t, dir) {
			if name == "out.pdf" {
				t.Fatal("out.pdf exists before the response completed")
			}
			if strings.HasPrefix(name, ".out.pdf.") && strings.HasSuffix(name, ".part") {
				info, err := os.Stat(filepath.Join(dir, name))
				testutil.NoError(t, err)
				if info.Size() > 0 {
					sawPart = true
				}
			}
		}
		if !sawPart {
			time.Sleep(10 * time.Millisecond)
		}
	}
	testutil.Require(t, sawPart, "partial file was not written while the response was blocked")
	unblock()
	select {
	case err := <-errCh:
		testutil.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("command did not finish")
	}
	testutil.Require(t, requests.Load() == 1, "requests = %d", requests.Load())
	got, err := os.ReadFile(outPath)
	testutil.NoError(t, err)
	sum := sha256.Sum256(got)
	testutil.Require(t, bytes.Equal(sum[:], hashBinaryPayload(binaryTotalBytes)), "file hash mismatch")
	info, err := os.Stat(outPath)
	testutil.NoError(t, err)
	if goruntime.GOOS != "windows" {
		testutil.Require(t, info.Mode().Perm() == 0o600, "mode = %#o", info.Mode().Perm())
	}
	testutil.Require(t, len(dirNames(t, dir)) == 1 && dirNames(t, dir)[0] == "out.pdf", "dir = %v", dirNames(t, dir))
}

func TestBuild_BinaryStdoutStreamsBeforeCompletion(t *testing.T) {
	isolateRuntime(t)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	started := make(chan struct{})
	srv := httptest.NewServer(pausedBinaryResponse(started, release))
	defer srv.Close()

	out := &hashingObservedWriter{observedWriter: observedWriter{wrote: make(chan struct{})}, sum: sha256.New()}
	errCh := startPausedDownload(t, srv.URL, "-", started, out)
	select {
	case <-out.wrote:
	case <-time.After(2 * time.Second):
		unblock()
		t.Fatal("stdout received no bytes before the response completed")
	}
	unblock()
	select {
	case err := <-errCh:
		testutil.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("command did not finish")
	}
	testutil.Require(t, bytes.Equal(out.sum.Sum(nil), hashBinaryPayload(binaryTotalBytes)), "stdout hash mismatch")
}
