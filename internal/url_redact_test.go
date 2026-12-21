package internal

import (
	"strings"
	"testing"
)

// redactCase is one input to RedactUrl. secrets lists text that must not
// appear in the output (the fake secret and each piece of it around a
// special character). keep lists harmless text that must stay.
type redactCase struct {
	name    string
	in      string
	secrets []string
	keep    []string
}

func checkRedacted(t *testing.T, tc redactCase) {
	t.Helper()
	got := RedactUrl(tc.in)
	for _, s := range tc.secrets {
		if strings.Contains(got, s) {
			t.Errorf("RedactUrl(%q) = %q, contains secret %q", tc.in, got, s)
		}
	}
	for _, k := range tc.keep {
		if !strings.Contains(got, k) {
			t.Errorf("RedactUrl(%q) = %q, want it to contain %q", tc.in, got, k)
		}
	}
}

func TestRedactUrlURLForm(t *testing.T) {
	cases := []redactCase{
		{
			name:    "plain",
			in:      "postgres://app:FAKEsecretPW@db.example.test:5432/appdb?sslmode=require",
			secrets: []string{"FAKEsecretPW"},
			keep:    []string{"postgres://", "a---p:", "@db.example.test:5432/appdb", "sslmode=require"},
		},
		{
			name:    "no password",
			in:      "postgres://app@db.example.test/appdb",
			secrets: []string{"app@"},
			keep:    []string{"a---p:", "@db.example.test/appdb"},
		},
		{
			name:    "digits then hash",
			in:      "postgres://app:1234#FAKEtail@db.example.test/appdb",
			secrets: []string{"1234", "FAKEtail"},
			keep:    []string{"postgres://"},
		},
		{
			name:    "digits then slash",
			in:      "postgres://app:1234/FAKEtail@db.example.test/appdb",
			secrets: []string{"1234", "FAKEtail"},
			keep:    []string{"postgres://"},
		},
		{
			name:    "digits then question mark",
			in:      "postgres://app:1234?FAKEtail@db.example.test/appdb",
			secrets: []string{"1234", "FAKEtail"},
			keep:    []string{"postgres://"},
		},
		{
			name:    "all special characters raw",
			in:      "postgres://app:FAKEaa/#?@:%zz FAKEbb@db.example.test/appdb",
			secrets: []string{"FAKEaa", "FAKEbb"},
			keep:    []string{"postgres://"},
		},
		{
			name:    "raw at and colon keep the host",
			in:      "postgres://app:FAKEaa@:%zz &FAKEbb@db.example.test/appdb",
			secrets: []string{"FAKEaa", "FAKEbb"},
			keep:    []string{"@db.example.test/appdb"},
		},
		{
			name:    "at sign in a secret query value",
			in:      "postgres://db.example.test/appdb?password=FAKEaa@FAKEbb",
			secrets: []string{"FAKEaa", "FAKEbb", "a---", "---F"},
			keep:    []string{"postgres://"},
		},
		{
			name:    "at sign in a secret query value with userinfo",
			in:      "postgres://app:FAKEpw@db.example.test/appdb?sslpassword=FAKEaa@FAKEbb&sslmode=disable",
			secrets: []string{"FAKEpw", "FAKEaa", "FAKEbb"},
			keep:    []string{"postgres://"},
		},
		{
			name:    "at sign in the path",
			in:      "postgres://app:FAKEpw@db.example.test/FAKEaa@FAKEbb",
			secrets: []string{"FAKEpw", "FAKEaa", "FAKEbb"},
			keep:    []string{"postgres://"},
		},
		{
			name:    "at sign in the fragment",
			in:      "postgres://db.example.test/appdb#FAKEaa@FAKEbb",
			secrets: []string{"FAKEaa", "FAKEbb"},
			keep:    []string{"postgres://"},
		},
	}

	// Each special character, raw and percent-encoded, between two
	// pieces of a fake password.
	specials := []struct{ label, raw, encoded string }{
		{"slash", "/", "%2F"},
		{"hash", "#", "%23"},
		{"question", "?", "%3F"},
		{"percent", "%", "%25"},
		{"at", "@", "%40"},
		{"colon", ":", "%3A"},
		{"bad escape", "%zz", "%25zz"},
		{"space", " ", "%20"},
		{"ampersand", "&", "%26"},
	}
	// A raw "/", "?" or "#" before the "@" makes the URL ambiguous, so
	// only the scheme stays. All other forms keep the host.
	ambiguous := map[string]bool{"/": true, "#": true, "?": true}
	for _, sp := range specials {
		for _, form := range []struct{ label, sep string }{{"raw", sp.raw}, {"encoded", sp.encoded}} {
			keep := []string{"db.example.test:5432", "/appdb", "sslmode=disable"}
			if ambiguous[form.sep] {
				keep = []string{"postgres://"}
			}
			cases = append(cases, redactCase{
				name:    sp.label + " " + form.label,
				in:      "postgres://app:FAKEaa" + form.sep + "FAKEbb@db.example.test:5432/appdb?sslmode=disable",
				secrets: []string{"FAKEaa", "FAKEbb"},
				keep:    keep,
			})
		}
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { checkRedacted(t, tc) })
	}
}

func TestRedactUrlQueryParams(t *testing.T) {
	names := []string{
		"password", "pass", "passwd", "pwd", "sslpassword",
		"PASSWORD", "Pwd", "client_secret", "SecretKey", "token", "api_token", "AccessToken",
		"pass%77ord", // "password" with an encoded "w"
	}
	for _, name := range names {
		for _, withUser := range []bool{false, true} {
			userinfo := ""
			label := name
			if withUser {
				userinfo = "app:FAKEuserPW@"
				label += " with userinfo"
			}
			tc := redactCase{
				name:    label,
				in:      "postgres://" + userinfo + "db.example.test/appdb?sslmode=disable&" + name + "=FAKEqueryPW&application_name=svc",
				secrets: []string{"FAKEqueryPW", "FAKEuserPW"},
				keep:    []string{"db.example.test/appdb", "sslmode=disable", "application_name=svc"},
			}
			t.Run(tc.name, func(t *testing.T) { checkRedacted(t, tc) })
		}
	}

	more := []redactCase{
		{
			name:    "semicolon separator",
			in:      "postgres://db.example.test/appdb?sslmode=disable;password=FAKEsemi",
			secrets: []string{"FAKEsemi"},
			keep:    []string{"db.example.test/appdb"},
		},
		{
			name:    "key with bad escape",
			in:      "postgres://db.example.test/appdb?pass%zz=FAKEbadkey",
			secrets: []string{"FAKEbadkey"},
			keep:    []string{"db.example.test/appdb"},
		},
		{
			name:    "repeated password",
			in:      "postgres://db.example.test/appdb?password=FAKEone&password=FAKEtwo",
			secrets: []string{"FAKEone", "FAKEtwo"},
			keep:    []string{"db.example.test/appdb"},
		},
		{
			name:    "password with ampersand in value encoded",
			in:      "postgres://db.example.test/appdb?password=FAKEaa%26FAKEbb&sslmode=disable",
			secrets: []string{"FAKEaa", "FAKEbb"},
			keep:    []string{"sslmode=disable"},
		},
	}
	for _, tc := range more {
		t.Run(tc.name, func(t *testing.T) { checkRedacted(t, tc) })
	}
}

func TestRedactUrlKeyValueForm(t *testing.T) {
	cases := []redactCase{
		{
			name:    "plain",
			in:      "host=db.example.test port=5432 user=app password=FAKEkvPW dbname=appdb sslmode=disable",
			secrets: []string{"FAKEkvPW", "user=app"},
			keep:    []string{"host=db.example.test", "port=5432", "user=a---p", "dbname=appdb", "sslmode=disable"},
		},
		{
			name:    "quoted with spaces",
			in:      "host=db.example.test password='FAKEone FAKEtwo' dbname=appdb",
			secrets: []string{"FAKEone", "FAKEtwo"},
			keep:    []string{"host=db.example.test", "dbname=appdb"},
		},
		{
			name:    "escaped quote",
			in:      `host=db.example.test password='FAKEaa\'FAKEbb' dbname=appdb`,
			secrets: []string{"FAKEaa", "FAKEbb"},
			keep:    []string{"host=db.example.test", "dbname=appdb"},
		},
		{
			name:    "escaped space unquoted",
			in:      `host=db.example.test password=FAKEaa\ FAKEbb dbname=appdb`,
			secrets: []string{"FAKEaa", "FAKEbb"},
			keep:    []string{"host=db.example.test", "dbname=appdb"},
		},
		{
			name:    "spaces around equals",
			in:      "host = db.example.test password = FAKEspaced dbname = appdb",
			secrets: []string{"FAKEspaced"},
			keep:    []string{"db.example.test", "appdb"},
		},
		{
			name:    "sslpassword",
			in:      "host=db.example.test sslpassword=FAKEsslPW sslkey=/etc/key.pem dbname=appdb",
			secrets: []string{"FAKEsslPW"},
			keep:    []string{"host=db.example.test", "sslkey=/etc/key.pem", "dbname=appdb"},
		},
		{
			name:    "upper case key",
			in:      "host=db.example.test PASSWORD=FAKEupper dbname=appdb",
			secrets: []string{"FAKEupper"},
			keep:    []string{"host=db.example.test", "dbname=appdb"},
		},
		{
			name:    "secret and token keys",
			in:      "host=db.example.test client_secret=FAKEcs auth_token=FAKEtok dbname=appdb",
			secrets: []string{"FAKEcs", "FAKEtok"},
			keep:    []string{"host=db.example.test", "dbname=appdb"},
		},
		{
			name:    "passfile is a path and stays",
			in:      "host=db.example.test passfile=/etc/pgpass password=FAKEpf",
			secrets: []string{"FAKEpf"},
			keep:    []string{"passfile=/etc/pgpass", "host=db.example.test"},
		},
		{
			name:    "url text inside a value",
			in:      "host=db.example.test password=FAKEaa://FAKEbb@x dbname=appdb",
			secrets: []string{"FAKEaa", "FAKEbb"},
			keep:    []string{"host=db.example.test", "dbname=appdb"},
		},
		{
			name:    "unbalanced quote",
			in:      "host=db.example.test password='FAKEunbalanced dbname=appdb",
			secrets: []string{"FAKEunbalanced"},
		},
		{
			name:    "trailing backslash",
			in:      `host=db.example.test password=FAKEtrail\`,
			secrets: []string{"FAKEtrail"},
		},
		{
			name:    "semicolon pairs",
			in:      "Server=db.example.test;User Id=app;Password=FAKEado;",
			secrets: []string{"FAKEado"},
		},
		{
			name:    "word without equals",
			in:      "host=db.example.test FAKEloose password=FAKEkv2",
			secrets: []string{"FAKEloose", "FAKEkv2"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { checkRedacted(t, tc) })
	}
}

func TestRedactUrlUnclassified(t *testing.T) {
	cases := []redactCase{
		{
			name:    "mysql form",
			in:      "app:FAKEmy@tcp(db.example.test:3306)/appdb?parseTime=true",
			secrets: []string{"FAKEmy"},
		},
		{
			name:    "opaque",
			in:      "postgres:app:FAKEopaque@db.example.test",
			secrets: []string{"FAKEopaque"},
		},
		{
			name:    "userinfo without scheme",
			in:      "app:FAKEnoscheme@db.example.test/appdb",
			secrets: []string{"FAKEnoscheme"},
		},
		{
			name:    "secret before at without colon",
			in:      "FAKEbare@db.example.test",
			secrets: []string{"FAKEbare"},
		},
		{
			name:    "control characters",
			in:      "postgres://app:FAKEctl\x7f@db.example.test/appdb",
			secrets: []string{"FAKEctl"},
		},
		{
			name:    "bad host",
			in:      "postgres://app:FAKEhost@db example test/appdb",
			secrets: []string{"FAKEhost"},
		},
		{
			name:    "garbage colons",
			in:      ":::FAKEcolon",
			secrets: []string{"FAKEcolon"},
		},
		{
			name:    "garbage percent",
			in:      "%%%FAKEpct",
			secrets: []string{"FAKEpct"},
		},
		{
			name:    "bad scheme",
			in:      "1postgres://app:FAKEbadscheme@db.example.test",
			secrets: []string{"FAKEbadscheme"},
		},
		{
			name: "empty",
			in:   "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { checkRedacted(t, tc) })
	}
}

// TestRedactUrlFailsClosed checks that input that is not classified gives
// the fixed placeholder and no input text.
func TestRedactUrlFailsClosed(t *testing.T) {
	for _, in := range []string{
		"host=db.example.test password='FAKEunbalanced",
		"app:FAKEmy@tcp(db.example.test:3306)/appdb",
		"%%%FAKEpct",
		"postgres://db.example.test/appdb?password=FAKEaa@FAKEbb",
		"postgres://app:FAKEaa/FAKEbb@db.example.test/appdb",
	} {
		got := RedactUrl(in)
		if !strings.Contains(got, "<unparsable dsn redacted>") {
			t.Errorf("RedactUrl(%q) = %q, want the placeholder", in, got)
		}
		if strings.Contains(got, "FAKE") || strings.Contains(got, "db.example.test") {
			t.Errorf("RedactUrl(%q) = %q, keeps input text", in, got)
		}
	}
}
