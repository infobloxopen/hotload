package internal

import (
	"net/url"
	"strings"
	"testing"
)

// unparsableRedacted is the placeholder of RedactUrl for an input that it
// cannot classify. It is repeated here so that this file also compiles
// against older versions of RedactUrl.
const unparsableRedacted = "<unparsable dsn redacted>"

type redactCase struct {
	name   string
	input  string
	absent []string // fake secrets (and parts of them) that must not appear
	keep   []string // harmless parts that must appear
}

func checkRedact(t *testing.T, tc redactCase) {
	t.Helper()
	got := RedactUrl(tc.input)
	for _, s := range tc.absent {
		if strings.Contains(got, s) {
			t.Errorf("RedactUrl(%q) = %q: contains secret %q", tc.input, got, s)
		}
	}
	for _, k := range tc.keep {
		if !strings.Contains(got, k) {
			t.Errorf("RedactUrl(%q) = %q: does not contain %q", tc.input, got, k)
		}
	}
}

func TestRedactUrlURLForm(t *testing.T) {
	cases := []redactCase{
		{
			name:   "plain",
			input:  "postgres://alice:FAKEpwSecret@db.example.test:5432/appdb?sslmode=disable",
			absent: []string{"FAKEpwSecret", "alice"},
			keep:   []string{"postgres://a---e:", "@db.example.test:5432/appdb", "sslmode=disable"},
		},
		{
			name:   "leading and trailing space",
			input:  "  postgres://alice:FAKEpwSecret@db.example.test/appdb \n",
			absent: []string{"FAKEpwSecret"},
			keep:   []string{"@db.example.test/appdb"},
		},
		{
			name:   "scheme-relative",
			input:  "//alice:FAKEpwSecret@db.example.test/appdb",
			absent: []string{"FAKEpwSecret"},
			keep:   []string{"@db.example.test/appdb"},
		},
		{
			name:   "numeric password part with raw slash",
			input:  "postgres://alice:4321/FAKEtail@db.example.test/appdb",
			absent: []string{"FAKEtail", "4321/"},
			keep:   []string{"@db.example.test/appdb"},
		},
		{
			name:   "numeric password part with raw hash",
			input:  "postgres://alice:4321#FAKEtail@db.example.test/appdb",
			absent: []string{"FAKEtail", ":4321"},
			keep:   []string{"@db.example.test/appdb"},
		},
		{
			name:   "invalid percent escape in password",
			input:  "postgres://alice:FAKEhead%zzFAKEtail@db.example.test/appdb",
			absent: []string{"FAKEhead", "FAKEtail", "%zz"},
			keep:   []string{"@db.example.test/appdb"},
		},
		{
			name:   "user only, password in query",
			input:  "postgres://alice@db.example.test/appdb?password=FAKEqsSecret&sslmode=require",
			absent: []string{"FAKEqsSecret"},
			keep:   []string{"@db.example.test/appdb", "sslmode=require", "password="},
		},
		{
			name:   "semicolon separator in query",
			input:  "postgres://db.example.test/appdb?sslmode=disable;password=FAKEqsSecret",
			absent: []string{"FAKEqsSecret"},
			keep:   []string{"db.example.test/appdb", "sslmode=disable"},
		},
		{
			name:   "invalid escape in query password",
			input:  "postgres://db.example.test/appdb?password=FAKEhead%zzFAKEtail",
			absent: []string{"FAKEhead", "FAKEtail"},
			keep:   []string{"db.example.test/appdb"},
		},
		{
			name:   "user in query",
			input:  "postgres://db.example.test/appdb?user=alice&password=FAKEqsSecret",
			absent: []string{"FAKEqsSecret", "alice"},
			keep:   []string{"db.example.test/appdb", "user=a---e"},
		},
		{
			name:   "at sign in query value hides more, not less",
			input:  "postgres://db.example.test/appdb?application_name=a@b&password=FAKEqsSecret",
			absent: []string{"FAKEqsSecret"},
		},
		{
			name:   "fragment",
			input:  "postgres://alice:FAKEpwSecret@db.example.test/appdb#FAKEfragment",
			absent: []string{"FAKEpwSecret", "FAKEfragment"},
			keep:   []string{"@db.example.test/appdb"},
		},
		{
			name:   "unparsable host part",
			input:  "postgres://alice:FAKEpwSecret@db.example.test:FAKEport/appdb",
			absent: []string{"FAKEpwSecret", "FAKEport"},
			keep:   []string{unparsableRedacted},
		},
	}

	// Each special character, raw and percent-encoded, between two
	// distinct halves of a fake password.
	for _, c := range []string{"/", "#", "?", "%", "@", ":"} {
		pw := "FAKEhead" + c + "FAKEtail"
		cases = append(cases,
			redactCase{
				name:   "raw " + c,
				input:  "postgres://alice:" + pw + "@db.example.test:5432/appdb?sslmode=disable",
				absent: []string{"FAKEhead", "FAKEtail"},
				keep:   []string{"@db.example.test:5432/appdb", "sslmode=disable"},
			},
			redactCase{
				name:   "encoded " + c,
				input:  "postgres://alice:" + url.QueryEscape(pw) + "@db.example.test:5432/appdb?sslmode=disable",
				absent: []string{"FAKEhead", "FAKEtail"},
				keep:   []string{"@db.example.test:5432/appdb", "sslmode=disable"},
			},
		)
	}

	// Each query parameter name that holds a secret.
	for _, name := range []string{
		"password", "pass", "passwd", "pwd", "sslpassword",
		"PASSWORD", "Pwd", "client_secret", "SecretKey", "api_token", "accessToken",
		"db_password", "passphrase", "passcode", "privateKey", "api_key",
		"credentials", "wallet%20password", "password+", "user_pwd",
	} {
		cases = append(cases, redactCase{
			name:   "query " + name,
			input:  "postgres://db.example.test:5432/appdb?sslmode=disable&" + name + "=FAKEqsSecret&connect_timeout=5",
			absent: []string{"FAKEqsSecret"},
			keep:   []string{"db.example.test:5432/appdb", "sslmode=disable", name + "=", "connect_timeout=5"},
		})
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { checkRedact(t, tc) })
	}
}

func TestRedactUrlKeyValueForm(t *testing.T) {
	cases := []redactCase{
		{
			name:   "plain",
			input:  "host=db.example.test port=5432 user=alice password=FAKEkvSecret dbname=appdb sslmode=disable",
			absent: []string{"FAKEkvSecret", "alice"},
			keep:   []string{"host=db.example.test", "port=5432", "user=a---e", "password=", "dbname=appdb", "sslmode=disable"},
		},
		{
			name:   "quoted with spaces",
			input:  "host=db.example.test password='FAKEhead FAKEtail' dbname=appdb",
			absent: []string{"FAKEhead", "FAKEtail"},
			keep:   []string{"host=db.example.test", "dbname=appdb"},
		},
		{
			name:   "quoted with escaped quote",
			input:  `host=db.example.test password='FAKEhead\'FAKEtail' dbname=appdb`,
			absent: []string{"FAKEhead", "FAKEtail"},
			keep:   []string{"host=db.example.test", "dbname=appdb"},
		},
		{
			name:   "unquoted with escaped space",
			input:  `host=db.example.test password=FAKEhead\ FAKEtail dbname=appdb`,
			absent: []string{"FAKEhead", "FAKEtail"},
			keep:   []string{"host=db.example.test", "dbname=appdb"},
		},
		{
			name:   "spaces around equal sign",
			input:  "host = db.example.test password = FAKEkvSecret dbname = appdb",
			absent: []string{"FAKEkvSecret"},
			keep:   []string{"host = db.example.test", "dbname = appdb"},
		},
		{
			name:   "sslpassword",
			input:  "host=db.example.test sslkey=/certs/client.key sslpassword=FAKEsslSecret dbname=appdb",
			absent: []string{"FAKEsslSecret", "/certs/client.key"},
			keep:   []string{"host=db.example.test", "sslkey=", "dbname=appdb"},
		},
		{
			name:   "secret and token keys",
			input:  "host=db.example.test client_secret=FAKEhead auth_token=FAKEtail dbname=appdb",
			absent: []string{"FAKEhead", "FAKEtail"},
			keep:   []string{"host=db.example.test", "dbname=appdb"},
		},
		{
			name:   "upper case key and duplicate key",
			input:  "host=db.example.test PASSWORD=FAKEhead password=FAKEtail dbname=appdb",
			absent: []string{"FAKEhead", "FAKEtail"},
			keep:   []string{"host=db.example.test", "dbname=appdb"},
		},
		{
			name:   "URL text inside a value",
			input:  "host=db.example.test sslrootcert=file:///certs/ca.pem password='a://FAKEkvSecret' dbname=appdb",
			absent: []string{"FAKEkvSecret"},
			keep:   []string{"host=db.example.test", "dbname=appdb"},
		},
		{
			name:  "passfile is a path and is kept",
			input: "host=db.example.test passfile=/home/app/.pgpass dbname=appdb",
			keep:  []string{"passfile=/home/app/.pgpass", "dbname=appdb"},
		},
		{
			name:   "secret key names outside the exact list",
			input:  "host=db.example.test db_password=FAKEdbpass passphrase=FAKEphrase privateKey=FAKEprivkey dbname=appdb",
			absent: []string{"FAKEdbpass", "FAKEphrase", "FAKEprivkey"},
			keep:   []string{"host=db.example.test", "dbname=appdb"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { checkRedact(t, tc) })
	}
}

func TestRedactUrlFailsClosed(t *testing.T) {
	cases := []redactCase{
		{
			name:   "unbalanced quote",
			input:  "host=db.example.test password='FAKEhead FAKEtail dbname=appdb",
			absent: []string{"FAKEhead", "FAKEtail"},
			keep:   []string{unparsableRedacted},
		},
		{
			name:   "trailing backslash",
			input:  `host=db.example.test password=FAKEhead\`,
			absent: []string{"FAKEhead"},
			keep:   []string{unparsableRedacted},
		},
		{
			name:   "word without equal sign",
			input:  "host=db.example.test FAKEloneSecret",
			absent: []string{"FAKEloneSecret"},
			keep:   []string{unparsableRedacted},
		},
		{
			name:   "user and password without scheme",
			input:  "alice:FAKEpwSecret@db.example.test/appdb",
			absent: []string{"FAKEpwSecret"},
			keep:   []string{unparsableRedacted},
		},
		{
			name:   "network and address form",
			input:  "alice:FAKEpwSecret@tcp(db.example.test:3306)/appdb?parseTime=true",
			absent: []string{"FAKEpwSecret"},
			keep:   []string{unparsableRedacted},
		},
		{
			name:   "garbage with spaces",
			input:  "FAKEhead FAKEtail",
			absent: []string{"FAKEhead", "FAKEtail"},
		},
		{
			name:   "garbage with invalid escape",
			input:  "FAKEhead%zzFAKEtail",
			absent: []string{"FAKEhead", "FAKEtail"},
		},
		{
			name:   "garbage with colons",
			input:  "::FAKEhead::FAKEtail",
			absent: []string{"FAKEhead", "FAKEtail"},
		},
		{
			name:   "garbage with control character",
			input:  "\x00FAKEhead",
			absent: []string{"FAKEhead"},
		},
		{
			name:  "empty",
			input: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { checkRedact(t, tc) })
	}
}

// An "@" is legal in a query value. net/url and the drivers read the whole
// value as the secret, so the part after the "@" must not become the host.
func TestRedactUrlAtSignInQuerySecret(t *testing.T) {
	cases := []redactCase{
		{
			name:   "query password is the last parameter",
			input:  "postgres://db.example.test/appdb?sslmode=require&password=FAKEP@ssw0rdTail",
			absent: []string{"FAKEP", "ssw0rdTail", "---P"},
			keep:   []string{"postgres://" + unparsableRedacted},
		},
		{
			name:   "query sslpassword with a host-like tail",
			input:  "postgres://alice:FAKEpwSecret@db.example.test/appdb?sslpassword=FAKEkey@tailpart:5432",
			absent: []string{"FAKEpwSecret", "FAKEkey", "tailpart"},
			keep:   []string{"postgres://" + unparsableRedacted},
		},
		{
			name:   "query password followed by a fragment",
			input:  "postgres://db.example.test/appdb?password=FAKEx@tailpart#frag",
			absent: []string{"FAKEx", "tailpart"},
			keep:   []string{"postgres://" + unparsableRedacted},
		},
		{
			name:   "query password followed by a path-like tail",
			input:  "postgres://db.example.test/appdb?password=FAKEhead@FAKEtail/x",
			absent: []string{"FAKEhead", "FAKEtail"},
		},
		{
			name:   "digits only",
			input:  "postgresql://db.example.test/app?password=0000@000000",
			absent: []string{"0000@", "000000", "---0"},
		},
		{
			// The user part ends at the ":" inside the password, so its
			// last character is a character of the password.
			name:   "secret query before an at sign in the fragment",
			input:  "postgres://db.example.test/appdb?password=FAKEheadZ:FAKEtail#x@tailhost",
			absent: []string{"FAKEheadZ", "FAKEtail", "---Z"},
		},
		{
			name:   "at sign in the fragment after a query",
			input:  "postgres://db.example.test/appdb?sslmode=disable#FAKEhead@FAKEtail",
			absent: []string{"FAKEhead", "FAKEtail"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { checkRedact(t, tc) })
	}
}

// A value that holds its own sensitive "key=value" pair is redacted too.
func TestRedactUrlNestedSecretPair(t *testing.T) {
	cases := []redactCase{
		{
			name:   "encoded in a query value",
			input:  "postgres://alice:FAKEpwSecret@db.example.test/appdb?options=-c%20password%3DFAKEopt&sslmode=disable",
			absent: []string{"FAKEpwSecret", "FAKEopt"},
			keep:   []string{"@db.example.test/appdb", "options=", "&sslmode=disable"},
		},
		{
			name:   "quoted key/value",
			input:  "host=db.example.test options='-c password=FAKEopt' dbname=appdb",
			absent: []string{"FAKEopt"},
			keep:   []string{"host=db.example.test", "options=", "dbname=appdb"},
		},
		{
			name:  "a nested pair without a secret is kept",
			input: "host=db.example.test options='-c search_path=app' dbname=appdb",
			keep:  []string{"options='-c search_path=app'"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { checkRedact(t, tc) })
	}
}

// A raw ";" in a query secret does not end the secret in the log line.
func TestRedactUrlSemicolonInQuerySecret(t *testing.T) {
	checkRedact(t, redactCase{
		input:  "postgres://db.example.test/appdb?password=FAKEab;FAKEcdTail&sslmode=disable",
		absent: []string{"FAKEab", "FAKEcdTail"},
		keep:   []string{"db.example.test/appdb", "password=", "&sslmode=disable"},
	})
}

// Connection strings with ";" between the pairs (as go-mssqldb and ODBC
// accept) are not libpq key/value strings. They must not come back
// unchanged.
func TestRedactUrlSemicolonSeparatedPairs(t *testing.T) {
	cases := []redactCase{
		{
			name:   "ADO.NET style",
			input:  "server=db.example.test;user id=alice;password=FAKEadoSecret;database=app",
			absent: []string{"FAKEadoSecret"},
			keep:   []string{unparsableRedacted},
		},
		{
			name:   "ODBC style",
			input:  "Server=db.example.test;Uid=alice;Pwd=FAKEodbcSecret;",
			absent: []string{"FAKEodbcSecret"},
			keep:   []string{unparsableRedacted},
		},
		{
			name:   "spaces after the separators",
			input:  "server=db.example.test; user id=alice; password=FAKEadoSecret; database=app",
			absent: []string{"FAKEadoSecret"},
			keep:   []string{unparsableRedacted},
		},
		{
			name:   "equal sign in an unquoted value",
			input:  "host=db.example.test options=x;pwd=FAKEkvSecret dbname=appdb",
			absent: []string{"FAKEkvSecret"},
			keep:   []string{unparsableRedacted},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { checkRedact(t, tc) })
	}
}
