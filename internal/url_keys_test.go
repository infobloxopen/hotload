package internal

import "testing"

// TestIsSecretKeyNames records the verdict for each parameter name. The
// list is a superset of the list of the main line: it also matches the
// name parts "pass", "pwd" and "key" in any name.
func TestIsSecretKeyNames(t *testing.T) {
	cases := []struct {
		key    string
		secret bool
	}{
		// Exact short names.
		{"pass", true},
		{"passwd", true},
		{"pwd", true},
		{"pw", true},
		{"PW", true},
		{"key", true},
		{"sig", true},
		{"auth", true},
		{"AUTH", true},
		{"a_uth", true},

		// TLS parameters.
		{"sslkey", true},
		{"SSLKey", true},
		{"ssl_key", true},
		{"ssl-key", true},
		{"sslpassword", true},
		{"sslkeylogfile", true},
		{"sslcert", false},
		{"sslrootcert", false},
		{"sslmode", false},
		{"sslinline", false},

		// Name parts.
		{"password", true},
		{"db_password", true},
		{"passphrase", true},
		{"client_secret", true},
		{"auth_token", true},
		{"credentials", true},
		{"api_key", true},
		{"privateKey", true},
		{"signature", true},
		{"x-amz-signature", true},

		// Paths and plain settings.
		{"passfile", false},
		{"PassFile", false},
		{"host", false},
		{"user", false},
		{"dbname", false},
		{"application_name", false},
		{"authority", false},
	}
	for _, tc := range cases {
		if got := isSecretKey(tc.key); got != tc.secret {
			t.Errorf("isSecretKey(%q) = %v, want %v", tc.key, got, tc.secret)
		}
	}
}
