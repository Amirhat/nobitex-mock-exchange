package e2e

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// syncBuffer is a race-safe writer for exec.Cmd output (the copier goroutine
// writes while the test may read on a timeout path).
type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// TestMockProcess boots the real cmd/mock binary against the committed
// scenario catalog, proves it serves CSV-driven data over real HTTP, and
// asserts a clean graceful shutdown on both SIGTERM and SIGINT.
func TestMockProcess(t *testing.T) {
	root := repoRoot(t)
	bin := filepath.Join(t.TempDir(), "nobitex-mock")
	build := exec.Command("go", "build", "-o", bin, "./cmd/mock")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build ./cmd/mock: %v\n%s", err, out)
	}

	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT} {
		t.Run(sig.String(), func(t *testing.T) {
			httpPort, wsPort := freePort(t), freePort(t)
			out := &syncBuffer{}
			cmd := exec.Command(bin, "--scenarios-folder", filepath.Join(root, "scenarios", "default"))
			cmd.Dir = root
			cmd.Stdout = out
			cmd.Stderr = out
			cmd.Env = append(os.Environ(),
				fmt.Sprintf("NOBITEX_SERVER_PORT=%d", httpPort),
				fmt.Sprintf("NOBITEX_WS_PORT=%d", wsPort),
				"NOBITEX_LOG_LEVEL=info",
			)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = cmd.Process.Kill() }()

			base := fmt.Sprintf("http://127.0.0.1:%d", httpPort)
			waitHTTPOK(t, base+"/health/live", 15*time.Second, out)

			// The committed btc-irt.csv snapshot at t=0 must be served.
			waitForServedBook(t, base+"/v3/orderbook/BTCIRT", 10*time.Second, out)

			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("exit after %s: %v\n%s", sig, err, out.String())
				}
			case <-time.After(15 * time.Second):
				t.Fatalf("no exit within 15s of %s\n%s", sig, out.String())
			}
			if s := out.String(); !strings.Contains(s, "shutting down") || !strings.Contains(s, "stopped") {
				t.Fatalf("graceful shutdown logs missing:\n%s", s)
			}
		})
	}
}

func waitHTTPOK(t *testing.T, url string, timeout time.Duration, out *syncBuffer) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		resp, err := http.Get(url)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%s never returned 200\n%s", url, out.String())
}

func waitForServedBook(t *testing.T, url string, timeout time.Duration, out *syncBuffer) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		resp, err := http.Get(url)
		if err == nil {
			var body struct {
				Status string      `json:"status"`
				Asks   [][2]string `json:"asks"`
				Bids   [][2]string `json:"bids"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&body)
			resp.Body.Close()
			if body.Status == "ok" && len(body.Asks) > 0 && len(body.Bids) > 0 {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%s never served the CSV book\n%s", url, out.String())
}
