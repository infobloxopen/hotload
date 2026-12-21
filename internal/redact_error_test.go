package internal

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestRedactError(t *testing.T) {
	sentinel := errors.New("sentinel")

	_, parseErr := url.Parse("postgres://alice:FAKEhead%zzFAKEtail@db.example.test/appdb")
	if parseErr == nil {
		t.Fatal("expected a parse error")
	}
	// url.Parse cuts the fragment first: the URL of this error is the DSN
	// up to the "#".
	_, hashParseErr := url.Parse("postgres://alice:FAKEhead#FAKEtail@db.example.test/appdb")
	if hashParseErr == nil {
		t.Fatal("expected a parse error")
	}
	_, shortHashParseErr := url.Parse("postgres://alice:ab#FAKEtail@db.example.test/appdb")
	if shortHashParseErr == nil {
		t.Fatal("expected a parse error")
	}

	cases := []struct {
		name      string
		err       error
		dsn       string
		absent    []string
		unchanged bool
	}{
		{
			name:   "url.Error for the DSN",
			err:    parseErr,
			dsn:    "postgres://alice:FAKEhead%zzFAKEtail@db.example.test/appdb",
			absent: []string{"FAKEhead", "FAKEtail", "%zz"},
		},
		{
			name:   "message quotes the whole key/value DSN",
			err:    fmt.Errorf("cannot parse %q: %w", "host=db.example.test password=FAKEkvSecret", sentinel),
			dsn:    "host=db.example.test password=FAKEkvSecret",
			absent: []string{"FAKEkvSecret"},
		},
		{
			name:   "message quotes the decoded password only",
			err:    fmt.Errorf("bad password FAKEhead/FAKEtail: %w", sentinel),
			dsn:    "postgres://alice:FAKEhead%2FFAKEtail@db.example.test/appdb",
			absent: []string{"FAKEhead", "FAKEtail"},
		},
		{
			name:   "message quotes a query password",
			err:    fmt.Errorf("bad option FAKEqsSecret: %w", sentinel),
			dsn:    "postgres://db.example.test/appdb?password=FAKEqsSecret",
			absent: []string{"FAKEqsSecret"},
		},
		{
			name:   "query password with an at sign",
			err:    fmt.Errorf("bad password %s: %w", "FAKEP@ssw0rdTail", sentinel),
			dsn:    "postgres://db.example.test/appdb?sslmode=require&password=FAKEP@ssw0rdTail",
			absent: []string{"FAKEP", "ssw0rdTail"},
		},
		{
			name:   "userinfo password when a query value has an at sign",
			err:    fmt.Errorf("password authentication failed: %s: %w", "FAKEpwSecret", sentinel),
			dsn:    "postgres://alice:FAKEpwSecret@db.example.test/appdb?sslpassword=FAKEkey@tailpart",
			absent: []string{"FAKEpwSecret"},
		},
		{
			name:   "query password with a raw semicolon",
			err:    fmt.Errorf("bad option %s: %w", "FAKEab;FAKEcdTail", sentinel),
			dsn:    "postgres://db.example.test/appdb?password=FAKEab;FAKEcdTail",
			absent: []string{"FAKEab", "FAKEcdTail"},
		},
		{
			name:   "secret key name outside the exact list",
			err:    fmt.Errorf("bad passphrase %s: %w", "FAKEphrase", sentinel),
			dsn:    "postgres://db.example.test/appdb?passphrase=FAKEphrase",
			absent: []string{"FAKEphrase"},
		},
		{
			name:   "ADO.NET style DSN",
			err:    fmt.Errorf("login failed: %q: %w", "FAKEadoSecret", sentinel),
			dsn:    "server=db.example.test;user id=alice;password=FAKEadoSecret;database=app",
			absent: []string{"FAKEadoSecret"},
		},
		{
			name:   "ODBC style DSN",
			err:    fmt.Errorf("login failed: %s: %w", "FAKEodbcSecret", sentinel),
			dsn:    "Server=db.example.test;Uid=alice;Pwd=FAKEodbcSecret;",
			absent: []string{"FAKEodbcSecret"},
		},
		{
			name:   "key/value DSN that does not tokenize",
			err:    fmt.Errorf(`missing "=" after %q in connection info string": %w`, "FAKEtail", sentinel),
			dsn:    "host=db.example.test password=FAKEhead FAKEtail dbname=appdb",
			absent: []string{"FAKEtail"},
		},
		{
			name:   "url.Error for a DSN with a hash in the password",
			err:    hashParseErr,
			dsn:    "postgres://alice:FAKEhead#FAKEtail@db.example.test/appdb",
			absent: []string{"FAKEhead", "FAKEtail"},
		},
		{
			name:   "url.Error for a DSN with a hash in the password, with spaces around the DSN",
			err:    hashParseErr,
			dsn:    " postgres://alice:FAKEhead#FAKEtail@db.example.test/appdb\n",
			absent: []string{"FAKEhead", "FAKEtail"},
		},
		{
			// Shorter than minSecretLen: only the url.Error branch hides it.
			name:   "url.Error for a DSN with a short password part before a hash",
			err:    shortHashParseErr,
			dsn:    "postgres://alice:ab#FAKEtail@db.example.test/appdb",
			absent: []string{`:ab"`, "FAKEtail"},
		},
		{
			name:   "message quotes the part of the password before a hash",
			err:    fmt.Errorf("parse %q: invalid port %q after host: %w", "postgres://alice:FAKEhead", ":FAKEhead", sentinel),
			dsn:    "postgres://alice:FAKEhead#FAKEtail@db.example.test/appdb",
			absent: []string{"FAKEhead", "FAKEtail"},
		},
		{
			name:   "message quotes the part of the password before a question mark",
			err:    fmt.Errorf("invalid port %q after host: %w", ":FAKEhead", sentinel),
			dsn:    "postgres://alice:FAKEhead?FAKEtail@db.example.test/appdb",
			absent: []string{"FAKEhead"},
		},
		{
			name:   "message quotes the part of the password before a slash",
			err:    fmt.Errorf("invalid port %q after host: %w", ":FAKEhead", sentinel),
			dsn:    "postgres://alice:FAKEhead/FAKEtail@db.example.test/appdb",
			absent: []string{"FAKEhead"},
		},
		{
			name: "key/value DSN with a space in the password, lib/pq message",
			// The format of the message is the one of lib/pq.
			err:    fmt.Errorf(`missing "=" after %q in connection info string"`, `b'c\d`),
			dsn:    `host=db.example.test password=FAKEa b'c\d dbname=appdb`,
			absent: []string{"b'c"},
		},
		{
			name:   "key/value DSN with an equals sign after a space in the password",
			err:    fmt.Errorf("unrecognized configuration parameter %q: %w", "b'cd", sentinel),
			dsn:    `host=db.example.test password=FAKEa b'cd=ef dbname=appdb`,
			absent: []string{"b'cd"},
		},
		{
			// url.Parse reads the text between the "@" and the "#" as the
			// host, and the driver quotes the host when it dials.
			name:   "message quotes the part of the password after an at sign",
			err:    fmt.Errorf("dial tcp: lookup %s: no such host: %w", "FAKEmid", sentinel),
			dsn:    "postgres://alice:FAKEhead@FAKEmid#tail@db.example.test/appdb",
			absent: []string{"FAKEmid"},
		},
		{
			name:   "message quotes the host part of the password without its port",
			err:    fmt.Errorf("dial tcp: lookup %s: no such host: %w", "FAKEmid", sentinel),
			dsn:    "postgres://alice:FAKEhead@FAKEmid:5432#tail@db.example.test/appdb",
			absent: []string{"FAKEmid"},
		},
		{
			name:   "message quotes a host part of the password with an equals sign",
			err:    fmt.Errorf("dial tcp: lookup %s: no such host: %w", "ab=cd", sentinel),
			dsn:    "postgres://alice:FAKEhead@ab=cd#tail@db.example.test/appdb",
			absent: []string{"ab=cd"},
		},
		{
			// url.Parse reads the text after the "?" as the query, and the
			// driver quotes the first word of a key ("+" is a space).
			name:   "message quotes a word of the password after a question mark",
			err:    fmt.Errorf(`missing "=" after %q in connection info string"`, "FAKEb"),
			dsn:    "postgres://alice:2024?FAKEb+c=d@db.example.test/appdb",
			absent: []string{"FAKEb"},
		},
		{
			name:   "key/value DSN with a question mark and a space in the password",
			err:    fmt.Errorf(`missing "=" after %q in connection info string"`, "FAKEword"),
			dsn:    "host=db.example.test password=FAKEa?b=c FAKEword dbname=appdb",
			absent: []string{"FAKEword"},
		},
		{
			name:   "key/value DSN with text after the closing quote",
			err:    fmt.Errorf(`missing "=" after %q in connection info string"`, `FA"KE'wo"rd`),
			dsn:    `host=db.example.test password='x'FA"KE'wo"rd dbname=appdb`,
			absent: []string{`KE'wo`},
		},
		{
			// A driver that reads its input rune by rune changes each byte
			// that is not valid UTF-8 to U+FFFD; strings.ToValidUTF8 gives
			// one U+FFFD for each run of such bytes.
			name:   "URL DSN with escapes of bytes that are not valid UTF-8, one U+FFFD for each byte",
			err:    fmt.Errorf("dial tcp: lookup %s: no such host: %w", "FAKE\ufffd\ufffdword", sentinel),
			dsn:    "postgres://alice:x@FAKE%E8%E9word?y@db.example.test/appdb",
			absent: []string{"FAKE", "word"},
		},
		{
			name:   "URL DSN with escapes of bytes that are not valid UTF-8, one U+FFFD for each run",
			err:    fmt.Errorf("dial tcp: lookup %s: no such host: %w", "FAKE\ufffdword", sentinel),
			dsn:    "postgres://alice:x@FAKE%E8%E9word?y@db.example.test/appdb",
			absent: []string{"FAKE", "word"},
		},
		{
			name:   "URL DSN with escapes of bytes that are not valid UTF-8, quoted with %+q",
			err:    fmt.Errorf("lookup %+q: %w", "FAKE\ufffd\ufffdword", sentinel),
			dsn:    "postgres://alice:x@FAKE%E8%E9word?y@db.example.test/appdb",
			absent: []string{"FAKE", "word"},
		},
		{
			name:      "message without the DSN is unchanged",
			err:       fmt.Errorf("connection refused: %w", sentinel),
			dsn:       "postgres://alice:FAKEpwSecret@db.example.test/appdb",
			unchanged: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactError(tc.err, tc.dsn)
			if got == nil {
				t.Fatal("RedactError returned nil")
			}
			for _, s := range tc.absent {
				if strings.Contains(got.Error(), s) {
					t.Errorf("RedactError() = %q: contains secret %q", got.Error(), s)
				}
			}
			if tc.unchanged && got != tc.err {
				t.Errorf("RedactError() changed an error that has no secret: %q", got.Error())
			}
			if !errors.Is(got, tc.err) {
				t.Errorf("errors.Is(RedactError(err), err) = false")
			}
			if errors.Is(tc.err, sentinel) && !errors.Is(got, sentinel) {
				t.Errorf("RedactError() lost the error chain")
			}
		})
	}

	// The secrets of each DSN are found: here the "@" of the first DSN is
	// encoded in the second one, which then has no userinfo.
	merged := "postgres://alice:FAKEpw:/x?application_name=x&y=%40db.example.test%2Fappdb"
	raw := "postgres://alice:FAKEpw:/x?y=@db.example.test/appdb"
	got := RedactError(fmt.Errorf("dial tcp: lookup %s: no such host: %w", "alice:FAKEpw:", sentinel), merged, raw)
	if strings.Contains(got.Error(), "FAKEpw") {
		t.Errorf("RedactError(merged, raw) = %q: contains secret %q", got.Error(), "FAKEpw")
	}
	if !errors.Is(got, sentinel) {
		t.Errorf("RedactError(merged, raw) lost the error chain")
	}

	// RedactOpenError replaces the form that the driver opened by the
	// RedactUrl form of the value as it was read. Here each part of the
	// password is shorter than minSecretLen, and the RedactUrl form of the
	// opened form keeps the query key "TBC".
	value := "postgres://alice:?TBC=TD 4D0@db.example.test/appdb"
	opened := "postgres://alice:?TBC=TD+4D0%40db.example.test%2Fappdb&application_name=x"
	got = RedactOpenError(fmt.Errorf("cannot parse %q: %w", opened, sentinel), value, opened)
	if strings.Contains(got.Error(), "TBC") || !strings.Contains(got.Error(), strconv.Quote(RedactUrl(value))) {
		t.Errorf("RedactOpenError(value, opened) = %q: expected the RedactUrl form of value and no %q", got.Error(), "TBC")
	}
	if !errors.Is(got, sentinel) {
		t.Errorf("RedactOpenError(value, opened) lost the error chain")
	}
	if RedactOpenError(nil, value, opened) != nil {
		t.Errorf("RedactOpenError(nil) is not nil")
	}

	if RedactError(nil, "postgres://alice:FAKEpwSecret@db.example.test/appdb") != nil {
		t.Errorf("RedactError(nil) is not nil")
	}
}
