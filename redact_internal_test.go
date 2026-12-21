package hotload

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/infobloxopen/hotload/v3/internal/dbfake"
	"github.com/infobloxopen/hotload/v3/internal/testutil"
	"github.com/infobloxopen/hotload/v3/logger"
)

// logTap receives each info log line while it is set. TestMain installs
// the forwarding logger once, before any goroutine starts, so that no test
// writes the global logger while a run loop reads it.
var logTap struct {
	sync.Mutex
	fn func(string)
}

func setLogTap(fn func(string)) {
	logTap.Lock()
	defer logTap.Unlock()
	logTap.fn = fn
}

func TestMain(m *testing.M) {
	logger.WithLogger(func(args ...any) {
		logTap.Lock()
		fn := logTap.fn
		logTap.Unlock()
		if fn != nil {
			fn(fmt.Sprint(args...))
		}
	})
	os.Exit(m.Run())
}

// chanStrategy is a strategy whose single watch is fed by the test.
type chanStrategy struct {
	initial string
	ch      chan string
	once    sync.Once
}

func (s *chanStrategy) Watch(ctx context.Context, pth string, pathQry string) (string, Watchable, error) {
	return s.initial, s, nil
}

func (s *chanStrategy) Values() <-chan string { return s.ch }

func (s *chanStrategy) Close() error {
	s.once.Do(func() { close(s.ch) })
	return nil
}

// redactDriverOnce registers the test driver once, so that the test can
// run with -count above 1 (drivers cannot be unregistered).
var redactDriverOnce sync.Once

// TestManagedConnTextHasNoSecret drives a group through a dial and a
// config change with connection strings that carry fake secrets, and
// checks every log line and hook event for them.
func TestManagedConnTextHasNoSecret(t *testing.T) {
	testutil.NoLeaks(t)
	resetHooks()
	defer resetHooks()

	secrets := []string{"FAKEkvSecret", "FAKEaa", "FAKEbb"}
	initial := "host=db.example.test port=5432 user=app password=FAKEkvSecret dbname=appdb sslmode=disable"
	next := "postgres://app:FAKEaa/FAKEbb@db.example.test:5432/appdb?sslmode=disable"

	var mu sync.Mutex
	var texts []string
	record := func(s string) {
		mu.Lock()
		defer mu.Unlock()
		texts = append(texts, s)
	}
	changed := make(chan struct{}, 1)
	setLogTap(record)
	defer setLogTap(nil)
	RegisterHooks(Hooks{
		OnConfigChange: func(ev ConfigChangeEvent) {
			record(fmt.Sprintf("%+v", ev))
			select {
			case changed <- struct{}{}:
			default:
			}
		},
		OnConnOpen:  func(ev ConnEvent) { record(fmt.Sprintf("%+v", ev)) },
		OnConnClose: func(ev ConnEvent) { record(fmt.Sprintf("%+v", ev)) },
	})

	strat := &chanStrategy{initial: initial, ch: make(chan string)}
	redactDriverOnce.Do(func() {
		RegisterSQLDriver("internal-test-redact-drv", &dbfake.Driver{Caps: dbfake.CapsModern})
	})
	RegisterStrategy("internal-test-redact-strat", strat)
	defer UnregisterStrategy("internal-test-redact-strat")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := newHdriver(ctx)
	name := "internal-test-redact-strat://internal-test-redact-drv/cfg"
	conn, err := h.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()

	strat.ch <- next
	select {
	case <-changed:
	case <-time.After(2 * time.Second):
		t.Fatal("no config change event")
	}
	conn, err = h.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()

	mu.Lock()
	defer mu.Unlock()
	if len(texts) == 0 {
		t.Fatal("no log lines or events recorded")
	}
	for _, s := range texts {
		for _, secret := range secrets {
			if strings.Contains(s, secret) {
				t.Errorf("log line or event contains secret %q: %s", secret, s)
			}
		}
	}
}

// TestMergeConnStringOptionsErrorHasNoSecret checks that the errors of
// mergeConnStringOptions do not repeat the connection string.
func TestMergeConnStringOptionsErrorHasNoSecret(t *testing.T) {
	options := map[string]string{"disable_cache": "true"}
	for _, dsn := range []string{
		"host=db.example.test password=FAKEmergeKV dbname=appdb",
		"postgres://app:FAKEaa/FAKEbb@db.example.test/appdb",
		"postgres://app:FAKEaa@db.example.test/appdb?password=FAKEbb%zz",
		"app:FAKEaa@tcp(db.example.test)/appdb",
	} {
		_, err := mergeConnStringOptions(dsn, options)
		if err == nil {
			continue
		}
		for _, secret := range []string{"FAKEmergeKV", "FAKEaa", "FAKEbb"} {
			if strings.Contains(err.Error(), secret) {
				t.Errorf("mergeConnStringOptions(%q) error %q contains secret %q", dsn, err, secret)
			}
		}
	}
}

// TestGetGroupErrorHasNoSecret checks that a connection string given to
// sql.Open in place of a hotload DSN does not reach the returned error.
func TestGetGroupErrorHasNoSecret(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := newHdriver(ctx)
	for _, name := range []string{
		"postgres://app:FAKEaa/FAKEbb@db.example.test/appdb",
		"postgres://app:FAKEaa@db example/appdb",
		"host=db.example.test password=FAKEaa\x7f",
	} {
		_, err := h.OpenConnector(name)
		if err == nil {
			t.Errorf("OpenConnector(%q) = nil error, want an error", name)
			continue
		}
		for _, secret := range []string{"FAKEaa", "FAKEbb"} {
			if strings.Contains(err.Error(), secret) {
				t.Errorf("OpenConnector(%q) error %q contains secret %q", name, err, secret)
			}
		}
	}
}
