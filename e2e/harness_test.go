package e2e

import (
	"bufio"
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/polymorfa/hypermeow"
	"github.com/polymorfa/hypermeow/store/sqlstore"
	"github.com/polymorfa/hypermeow/types/events"
	waLog "github.com/polymorfa/hypermeow/util/log"
	"github.com/purpshell/meowcaller"
	"github.com/rs/zerolog"
	_ "modernc.org/sqlite"
)

// barbackServer is a running Barback mock server process.
type barbackServer struct {
	port      int
	relayPort int
	rootKey   [32]byte
	logs      *lockedBuffer
}

type lockedBuffer struct {
	mu sync.Mutex
	sb strings.Builder
}

func (b *lockedBuffer) add(line string) {
	b.mu.Lock()
	b.sb.WriteString(line)
	b.sb.WriteByte('\n')
	b.mu.Unlock()
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sb.String()
}

var rootKeyLine = regexp.MustCompile(`Mock Root Public Key \(hex\): ([0-9a-f]+)`)

func freePort(t *testing.T, network string) int {
	t.Helper()
	if network == "udp" {
		c, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		return c.LocalAddr().(*net.UDPAddr).Port
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// startBarback runs the binary named by BARBACK_BIN and waits until it prints its
// Noise root key. The test is skipped when BARBACK_BIN is not set.
func startBarback(t *testing.T) *barbackServer {
	t.Helper()
	bin := os.Getenv("BARBACK_BIN")
	if bin == "" {
		t.Skip("BARBACK_BIN not set; skipping Barback end-to-end test")
	}
	s := &barbackServer{port: freePort(t, "tcp"), relayPort: freePort(t, "udp"), logs: &lockedBuffer{}}
	cmd := exec.Command(bin, "--port", fmt.Sprint(s.port), "--no-tls", "--pairing-delay", "0")
	cmd.Env = append(os.Environ(),
		fmt.Sprintf("BARBACK_WEBRTC_RELAY_PORT=%d", s.relayPort),
		"RUST_LOG="+envOr("BARBACK_LOG", "info"),
	)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout = io.Discard
	if err := cmd.Start(); err != nil {
		t.Fatalf("start barback: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if t.Failed() || os.Getenv("BARBACK_DUMP_LOGS") != "" {
			t.Logf("barback logs:\n%s", s.logs.String())
		}
	})
	keyCh := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 1<<20), 1<<24)
		for sc.Scan() {
			line := sc.Text()
			s.logs.add(line)
			if m := rootKeyLine.FindStringSubmatch(line); m != nil {
				select {
				case keyCh <- m[1]:
				default:
				}
			}
		}
	}()
	select {
	case k := <-keyCh:
		raw, err := hex.DecodeString(k)
		if err != nil {
			t.Fatalf("root key: %v", err)
		}
		if len(raw) == 33 {
			raw = raw[1:]
		}
		copy(s.rootKey[:], raw)
	case <-time.After(30 * time.Second):
		t.Fatalf("barback did not print its root key:\n%s", s.logs.String())
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", s.port))
		if err == nil {
			c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("barback did not listen: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return s
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// peer is one paired hypermeow client with a meowcaller client on top.
type peer struct {
	name string
	wa   *whatsmeow.Client
	mc   *meowcaller.Client
}

// pairPeer creates a fresh linked device, pairs it through Barback's mock phone and
// connects it. configure runs on the meowcaller client before the socket connects.
func (s *barbackServer) pairPeer(t *testing.T, name string, opts ...meowcaller.Option) *peer {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	dbLog := waLog.Noop
	container, err := sqlstore.New(ctx, "sqlite", fmt.Sprintf("file:%s-%d?mode=memory&cache=shared&_pragma=foreign_keys(1)", name, time.Now().UnixNano()), dbLog)
	if err != nil {
		t.Fatalf("%s: sqlstore: %v", name, err)
	}
	device := container.NewDevice()
	cli := whatsmeow.NewClient(device, waLog.Noop)
	authority := s.rootKey
	cli.SocketConfig = &whatsmeow.SocketConfig{
		URL:                       fmt.Sprintf("ws://127.0.0.1:%d/ws/chat", s.port),
		Origin:                    "https://web.whatsapp.com",
		NoiseCertificateAuthority: &authority,
	}
	var logger zerolog.Logger
	if os.Getenv("MEOWCALLER_E2E_LOG") != "" {
		logger = zerolog.New(zerolog.ConsoleWriter{Out: os.Stderr}).With().Str("peer", name).Timestamp().Logger().Level(zerolog.DebugLevel)
	} else {
		logger = zerolog.Nop()
	}
	mc := meowcaller.NewClient(cli, append([]meowcaller.Option{meowcaller.WithLogger(logger)}, opts...)...)

	connected := make(chan struct{}, 1)
	cli.AddEventHandler(func(evt any) {
		if _, ok := evt.(*events.Connected); ok {
			select {
			case connected <- struct{}{}:
			default:
			}
		}
	})
	qr, err := cli.GetQRChannel(ctx)
	if err != nil {
		t.Fatalf("%s: qr channel: %v", name, err)
	}
	if err := cli.Connect(); err != nil {
		t.Fatalf("%s: connect: %v", name, err)
	}
	t.Cleanup(cli.Disconnect)
	scanned := false
	for item := range qr {
		switch item.Event {
		case "code":
			if scanned {
				continue
			}
			scanned = true
			resp, err := http.Post(fmt.Sprintf("http://127.0.0.1:%d/admin/mock-phone/scan-qr", s.port), "text/plain", strings.NewReader(item.Code))
			if err != nil {
				t.Fatalf("%s: scan qr: %v", name, err)
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("%s: scan qr status %d: %s", name, resp.StatusCode, body)
			}
		case "success":
		default:
			if item.Event != "success" {
				t.Fatalf("%s: pairing event %q: %v", name, item.Event, item.Error)
			}
		}
	}
	select {
	case <-connected:
	case <-ctx.Done():
		t.Fatalf("%s: never connected after pairing", name)
	}
	if cli.Store.ID == nil {
		t.Fatalf("%s: no JID after pairing", name)
	}
	return &peer{name: name, wa: cli, mc: mc}
}

// phone is the peer's phone number, the target for an outbound call.
func (p *peer) phone() string { return p.wa.Store.ID.User }

// toneSource is an endless 440 Hz tone.
type toneSource struct{ phase float64 }

func (s *toneSource) ReadFrame() ([]float32, error) {
	frame := make([]float32, meowcaller.FrameSamples)
	step := 2 * math.Pi * 440 / 16000
	for i := range frame {
		frame[i] = float32(0.3 * math.Sin(s.phase))
		s.phase += step
	}
	return frame, nil
}

func (s *toneSource) Close() error { return nil }

// audioCounter counts decoded frames that carry real signal.
type audioCounter struct{ frames, loud atomic.Int64 }

func (a *audioCounter) WriteFrame(frame []float32) error {
	a.frames.Add(1)
	var sum float64
	for _, v := range frame {
		sum += float64(v) * float64(v)
	}
	if len(frame) > 0 && math.Sqrt(sum/float64(len(frame))) > 0.02 {
		a.loud.Add(1)
	}
	return nil
}

func (a *audioCounter) Close() error { return nil }

func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
