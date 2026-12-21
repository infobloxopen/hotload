package hotload

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
)

// These tests check that no error built from a connection string leaves
// the package with the secrets of that connection string.

func assertNoSecret(t *testing.T, what string, err error, secrets ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: expected an error", what)
	}
	for _, s := range secrets {
		if strings.Contains(err.Error(), s) {
			t.Errorf("%s: error %q contains secret %q", what, err.Error(), s)
		}
	}
}

func TestMergeConnStringOptionsErrorHasNoSecret(t *testing.T) {
	options := map[string]string{"a": "b"}
	cases := []struct {
		name    string
		dsn     string
		secrets []string
	}{
		{"key/value form", "host=db.example.test password=FAKEkvSecret dbname=appdb", []string{"FAKEkvSecret"}},
		{"bad escape in password", "postgres://alice:FAKEhead%zzFAKEtail@db.example.test/appdb", []string{"FAKEhead", "FAKEtail", "%zz"}},
		{"bad port from raw slash", "postgres://alice:FAKEhead/FAKEtail@db.example.test/appdb", []string{"FAKEhead", "FAKEtail"}},
		{"bad escape in query", "postgres://db.example.test/appdb?password=FAKEhead%zzFAKEtail", []string{"FAKEhead", "FAKEtail", "%zz"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := mergeConnStringOptions(tc.dsn, options)
			assertNoSecret(t, "mergeConnStringOptions", err, tc.secrets...)
		})
	}
}

func TestHdriverOpenParseErrorHasNoSecret(t *testing.T) {
	h := &hdriver{ctx: context.Background(), cgroup: make(map[string]*chanGroup)}
	_, err := h.Open("fsnotify://alice:FAKEhead%zzFAKEtail@postgres/tmp/dsn.txt")
	assertNoSecret(t, "hdriver.Open", err, "FAKEhead", "FAKEtail", "%zz")
}

var errQuotingDriverSentinel = errors.New("quoting driver failed")

// quotingDriver fails like drivers that quote the connection string in
// their errors.
type quotingDriver struct{}

func (quotingDriver) Open(name string) (driver.Conn, error) {
	if _, err := url.Parse(name); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("cannot parse %q: %w", name, errQuotingDriverSentinel)
}

func TestChanGroupOpenDriverErrorHasNoSecret(t *testing.T) {
	cases := []struct {
		name    string
		dsn     string
		secrets []string
	}{
		{"url form", "postgres://alice:FAKEpwSecret@db.example.test/appdb", []string{"FAKEpwSecret"}},
		{"key/value form", "host=db.example.test password='FAKEhead FAKEtail' dbname=appdb", []string{"FAKEhead", "FAKEtail"}},
		{"url form that does not parse", "postgres://alice:FAKEhead%zzFAKEtail@db.example.test/appdb", []string{"FAKEhead", "FAKEtail", "%zz"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			cg := &chanGroup{
				name:      "fsnotify://postgres/tmp/dsn.txt",
				value:     tc.dsn,
				parentCtx: ctx,
				ctx:       ctx,
				cancel:    cancel,
				sqlDriver: &driverInstance{driver: quotingDriver{}},
			}
			_, err := cg.Open()
			assertNoSecret(t, "chanGroup.Open", err, tc.secrets...)
		})
	}

	// The error chain of the driver is kept.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cg := &chanGroup{
		value:     "postgres://alice:FAKEpwSecret@db.example.test/appdb",
		parentCtx: ctx,
		ctx:       ctx,
		cancel:    cancel,
		sqlDriver: &driverInstance{driver: quotingDriver{}},
	}
	if _, err := cg.Open(); !errors.Is(err, errQuotingDriverSentinel) {
		t.Errorf("chanGroup.Open: errors.Is(err, driver error) = false for %v", err)
	}
}
