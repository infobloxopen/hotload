package hotload

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/lib/pq"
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
		{"hash in password", "postgres://alice:FAKEhead#FAKEtail@db.example.test/appdb", []string{"FAKEhead", "FAKEtail"}},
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

	// url.Parse cuts the fragment first, so its error quotes only the text
	// before the "#".
	_, err = h.Open("fsnotify://alice:FAKEhead#FAKEtail@postgres/tmp/dsn.txt")
	assertNoSecret(t, "hdriver.Open", err, "FAKEhead", "FAKEtail")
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
	options := map[string]string{"application_name": "x"}
	cases := []struct {
		name    string
		dsn     string
		options map[string]string
		secrets []string
	}{
		{"url form", "postgres://alice:FAKEpwSecret@db.example.test/appdb", nil, []string{"FAKEpwSecret"}},
		{"key/value form", "host=db.example.test password='FAKEhead FAKEtail' dbname=appdb", nil, []string{"FAKEhead", "FAKEtail"}},
		{"url form that does not parse", "postgres://alice:FAKEhead%zzFAKEtail@db.example.test/appdb", nil, []string{"FAKEhead", "FAKEtail", "%zz"}},
		// url.Parse cuts the fragment first, so its error quotes only the
		// text before the "#".
		{"url form with a hash in the password", "postgres://alice:FAKEhead#FAKEtail@db.example.test/appdb", nil, []string{"FAKEhead", "FAKEtail"}},
		{"url form with a hash and a slash in the password", "postgres://alice:FAKEhead#FAKEmid/FAKEtail@db.example.test/appdb", nil, []string{"FAKEhead", "FAKEmid", "FAKEtail"}},
		// The driver options make chanGroup.Open read the text after a raw
		// "?" in the password as a query key and encode it again: "!"
		// becomes "%21" and "@" becomes "%40", so the merged DSN has no
		// userinfo and RedactUrl keeps the key.
		{"driver options, a question mark and an exclamation mark in the password", "postgres://alice:2024?FAKEsecret!Word@db.example.test/appdb", options, []string{"FAKEsecret", "FAKEsecret%21Word"}},
		{"driver options, a question mark and parentheses in the password", "postgres://alice:?FAKE(secret)Word@db.example.test:5432/appdb?sslmode=disable", options, []string{"FAKE%28secret", "FAKE%28secret%29Word"}},
		// Each part between the two "?" is shorter than minSecretLen; the
		// encoded key holds them joined: "ab%3Fcd".
		{"driver options and two question marks in the password", "postgres://alice:?ab?cd&x@db.example.test:5432/appdb?sslmode=disable", options, []string{"ab%3Fcd"}},
		// url.Values.Encode encodes each key as a whole, with "+" for a
		// space, and url.URL.String encodes the path.
		{"driver options and a plus sign after an ampersand in the password", "postgres://alice:?ab&+cdE@db.example.test/appdb", options, []string{"+cdE"}},
		{"driver options and an at sign after a question mark in the password", "postgres://alice:?P@$<H+7!}_C*@db.example.test/appdb", options, []string{"P%40"}},
		{"driver options, two question marks and a long word in the password", "postgres://alice:?FKX?M+longword9@db.example.test/appdb", options, []string{"FKX%3F"}},
		{"driver options and a path in the password", "postgres://alice:/FK<x,y>pw?x@db.example.test/appdb", options, []string{"FK%3C", "%3Epw"}},
		// Each part of these passwords is shorter than minSecretLen. The
		// merged DSN is replaced as a whole by the RedactUrl form of the
		// DSN as it was read.
		{"driver options and short parts after a question mark in the password", "postgres://alice:?TBC=TD 4D0@db.example.test/appdb", options, []string{"TBC", "4D0"}},
		{"driver options and short parts around an at sign in the password", "postgres://alice:XN@?QA@db.example.test/appdb", options, []string{"XN@", "?QA"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := openWithDriverOptions(quotingDriver{}, tc.dsn, tc.options)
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

// TestChanGroupOpenLogFormHasNoSecret checks the RedactUrl form that a
// managed connection logs. The driver options encode the query again, so
// the "@" of the password becomes "%40" and the merged DSN has no userinfo.
func TestChanGroupOpenLogFormHasNoSecret(t *testing.T) {
	conn, err := openWithDriverOptions(&testConn{}, "postgres://alice:2024?FAKEsecret!Word@db.example.test/appdb", map[string]string{"application_name": "x"})
	if err != nil {
		t.Fatalf("chanGroup.Open: %v", err)
	}
	mc, ok := conn.(*managedConn)
	if !ok {
		t.Fatalf("chanGroup.Open: got %T, expected *managedConn", conn)
	}
	for _, s := range []string{"FAKEsecret", "Word"} {
		if strings.Contains(mc.redactDsn, s) {
			t.Errorf("chanGroup.Open: log form %q contains secret %q", mc.redactDsn, s)
		}
	}
}

// openWithDriver opens dsn through a chanGroup with the driver d.
func openWithDriver(d driver.Driver, dsn string) (driver.Conn, error) {
	return openWithDriverOptions(d, dsn, nil)
}

// openWithDriverOptions opens dsn through a chanGroup with the driver d
// and the driver options options.
func openWithDriverOptions(d driver.Driver, dsn string, options map[string]string) (driver.Conn, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cg := &chanGroup{
		name:      "fsnotify://postgres/tmp/dsn.txt",
		value:     dsn,
		parentCtx: ctx,
		ctx:       ctx,
		cancel:    cancel,
		sqlDriver: &driverInstance{driver: d, options: options},
	}
	return cg.Open()
}

var errNoDNS = errors.New("no name resolution in this test")

// noDNSDialer dials with a resolver that always fails. A host name then
// fails in the lookup, and the error of the net package quotes it. No
// DNS query is sent.
type noDNSDialer struct{}

func (noDNSDialer) dialer() *net.Dialer {
	return &net.Dialer{Resolver: &net.Resolver{
		PreferGo: true,
		Dial: func(context.Context, string, string) (net.Conn, error) {
			return nil, errNoDNS
		},
	}}
}

func (d noDNSDialer) Dial(network, address string) (net.Conn, error) {
	return d.dialer().Dial(network, address)
}

func (d noDNSDialer) DialTimeout(network, address string, timeout time.Duration) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return d.DialContext(ctx, network, address)
}

func (d noDNSDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return d.dialer().DialContext(ctx, network, address)
}

// noDNSDriver opens a connection with lib/pq, as pq.Driver does, through
// noDNSDialer.
type noDNSDriver struct{}

func (noDNSDriver) Open(name string) (driver.Conn, error) {
	return pq.DialOpen(noDNSDialer{}, name)
}

// TestChanGroupOpenLibPQDialErrorHasNoSecret uses the real lib/pq driver.
// url.Parse reads the text between a raw "@" in the password and the next
// "/", "?" or "#" as the host. lib/pq dials that host, and the lookup error
// quotes it.
func TestChanGroupOpenLibPQDialErrorHasNoSecret(t *testing.T) {
	cases := []struct {
		name    string
		dsn     string
		options map[string]string
		secrets []string
	}{
		{"at and hash in the password", "postgres://alice:FAKEhead@FAKEmid#tail@db.example.test/appdb", nil, []string{"FAKEhead", "FAKEmid"}},
		{"at and question mark in the password", "postgres://alice:FAKEhead@FAKEmid?tail@db.example.test/appdb", nil, []string{"FAKEhead", "FAKEmid"}},
		{"at and slash in the password", "postgres://alice:FAKEhead@FAKEmid/tail@db.example.test/appdb", nil, []string{"FAKEhead", "FAKEmid"}},
		{"at, hash and a port", "postgres://alice:Spring@FAKE2026#x@db.example.test:5432/appdb?sslmode=disable", nil, []string{"FAKE2026"}},
		{"at, port and hash in the password", "postgres://alice:FAKEhead@FAKEmid:5432#tail@db.example.test/appdb", nil, []string{"FAKEhead", "FAKEmid"}},
		// A host can hold "=": the parts around it are too short to find.
		{"at, equals sign and hash in the password", "postgres://alice:FAKEhead@ab=cd#tail@db.example.test/appdb", nil, []string{"ab=cd"}},
		// The driver options make chanGroup.Open encode the query again:
		// the "@" becomes "%40", and the merged DSN has no userinfo.
		{"driver options and a colon in the password", "postgres://alice:FAKEpw:/x?y=@db.example.test/appdb", map[string]string{"application_name": "x"}, []string{"FAKEpw"}},
		// lib/pq reads its key/value string rune by rune and changes each
		// byte that is not valid UTF-8 to U+FFFD: lookup FAKE\ufffdword.
		{"at and an escape of a byte that is not valid UTF-8", "postgres://alice:x@FAKE%E8word?y@db.example.test/appdb", nil, []string{"FAKE"}},
		{"at and escapes of two bytes that are not valid UTF-8", "postgres://alice:x@FAKE%E8%E9word?y@db.example.test/appdb", nil, []string{"FAKE"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := openWithDriverOptions(noDNSDriver{}, tc.dsn, tc.options)
			var dnsErr *net.DNSError
			if !errors.As(err, &dnsErr) {
				t.Fatalf("chanGroup.Open: expected a lookup error, got %v", err)
			}
			assertNoSecret(t, "chanGroup.Open", err, tc.secrets...)
		})
	}
}

// TestChanGroupOpenLibPQErrorHasNoSecret uses the real lib/pq driver. Each
// connection string fails in the parser of the driver, before it dials.
func TestChanGroupOpenLibPQErrorHasNoSecret(t *testing.T) {
	cases := []struct {
		name    string
		dsn     string
		secrets []string
	}{
		{"url form with a hash in the password", "postgres://alice:FAKEhead#FAKEtail@db.example.test/appdb", []string{"FAKEhead", "FAKEtail"}},
		{"url form with a bad escape in the password", "postgres://alice:FAKEhead%zzFAKEtail@db.example.test/appdb", []string{"FAKEhead", "FAKEtail", "%zz"}},
		// lib/pq quotes the word after the space: missing "=" after "b'c\\d".
		{"key/value form with a space in the password", `host=db.example.test password=FAKEa b'c\d dbname=appdb`, []string{"FAKEa", "b'c"}},
		// url.Parse reads the text after a raw "?" in the password as the
		// query. lib/pq copies each query key, with "+" read as a space,
		// and quotes the first word of the key: missing "=" after "FAKEb".
		{"url form with a port-like part and a question mark in the password", "postgres://alice:2024?FAKEb+c=d@db.example.test/appdb", []string{"FAKEb"}},
		{"url form with a question mark at the start of the password", "postgres://alice:?FAKEb+FAKEc=@db.example.test/appdb", []string{"FAKEb", "FAKEc"}},
		{"url form with an at sign and a question mark in the password", "postgres://alice:@x?FAKEb+c=d@db.example.test/appdb", []string{"FAKEb"}},
		// libpq does not end an unquoted value at "?" or "&".
		{"key/value form with a question mark and a space in the password", "host=db.example.test user=alice password=FAKEa?b=c FAKEword dbname=appdb", []string{"FAKEa", "FAKEword"}},
		{"key/value form with an ampersand and a space in the password", "host=db.example.test password=FAKE&h=x PlainWord9 dbname=appdb", []string{"PlainWord9"}},
		// libpq ends the quoted value at the second quote and reads the
		// text after it as a key.
		{"key/value form with text after the closing quote", `host=db.example.test password='x'FA"KE'wo"rd dbname=appdb`, []string{`KE'wo`}},
		// url.Parse starts the query at the first "?", so a later "?" is a
		// byte of the query key: missing "=" after "ab?cd". Each part
		// around the second "?" is shorter than minSecretLen.
		{"url form with two question marks in the password", "postgres://alice:?ab?cd+x@db.example.test:5432/appdb?sslmode=disable", []string{"ab?cd"}},
		{"url form with two question marks and an escape that is not valid UTF-8", "postgres://alice:?ab?c%E8d+x@db.example.test:5432/appdb?sslmode=disable", []string{"ab?c"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// noDNSDriver: a case that passes the parser sends no DNS query.
			_, err := openWithDriver(noDNSDriver{}, tc.dsn)
			if err == nil || !strings.Contains(err.Error(), "connection info string") && !strings.Contains(err.Error(), "invalid connection string") {
				t.Fatalf("chanGroup.Open: expected a parse error of lib/pq, got %v", err)
			}
			assertNoSecret(t, "chanGroup.Open", err, tc.secrets...)
		})
	}
}

// TestChanGroupOpenLibPQOptionsParseErrorHasNoSecret uses the lib/pq
// driver with driver options. mergeConnStringOptions reads the DSN with
// url.ParseRequestURI, which does not cut a fragment: a raw "#" in the
// password becomes a part of a query key, and lib/pq quotes the first
// word of that key.
func TestChanGroupOpenLibPQOptionsParseErrorHasNoSecret(t *testing.T) {
	// Each part of "FK#ab" between "#" and spaces is shorter than
	// minSecretLen, so only the whole word can be found.
	dsn := "postgres://alice:?FK#ab FAKEword=x@db.example.test/appdb"
	_, err := openWithDriverOptions(noDNSDriver{}, dsn, map[string]string{"application_name": "x"})
	if err == nil || !strings.Contains(err.Error(), "connection info string") {
		t.Fatalf("chanGroup.Open: expected a parse error of lib/pq, got %v", err)
	}
	assertNoSecret(t, "chanGroup.Open", err, "FK#ab")
}
