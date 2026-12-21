package internal

import "testing"

// TestRedactUrlTLSMaterial checks the TLS parameters. With "sslinline",
// some drivers read sslcert, sslkey and sslrootcert as PEM text, not as
// file paths. A private key is a secret in both forms.
func TestRedactUrlTLSMaterial(t *testing.T) {
	const (
		pemKeyURL  = "-----BEGIN%20PRIVATE%20KEY-----%0AFAKEinlineKeyMaterial%0A-----END%20PRIVATE%20KEY-----"
		pemCertURL = "-----BEGIN%20CERTIFICATE-----%0AFAKEinlineCertBody%0A-----END%20CERTIFICATE-----"
		pemKeyKV   = "-----BEGIN PRIVATE KEY-----\nFAKEkvKeyMaterial\n-----END PRIVATE KEY-----"
		pemCertKV  = "-----BEGIN CERTIFICATE-----\nFAKEkvCertBody\n-----END CERTIFICATE-----"
	)
	cases := []redactCase{
		// URL form.
		{
			name:    "url inline private key",
			in:      "postgres://alice@db.example.test/appdb?sslmode=require&sslinline=true&sslkey=" + pemKeyURL,
			secrets: []string{"FAKEinlineKeyMaterial", "BEGIN", "PRIVATE"},
			keep:    []string{"@db.example.test/appdb", "sslmode=require", "sslinline=true", "sslkey="},
		},
		{
			name:    "url inline cert and root cert without PEM markers",
			in:      "postgres://db.example.test/appdb?sslinline=true&sslcert=FAKEinlineCert&sslrootcert=FAKEinlineRoot",
			secrets: []string{"FAKEinlineCert", "FAKEinlineRoot"},
			keep:    []string{"db.example.test/appdb", "sslinline=true", "sslcert=", "sslrootcert="},
		},
		{
			name:    "url inline flag after the cert",
			in:      "postgres://db.example.test/appdb?sslcert=FAKEcertFirst&sslrootcert=FAKErootFirst&sslinline=1",
			secrets: []string{"FAKEcertFirst", "FAKErootFirst"},
			keep:    []string{"db.example.test/appdb", "sslinline=1"},
		},
		{
			name:    "url inline flag in a semicolon pair",
			in:      "postgres://db.example.test/appdb?sslmode=require;sslinline=true&sslcert=FAKEcertSemi",
			secrets: []string{"FAKEcertSemi"},
			keep:    []string{"db.example.test/appdb", "sslmode=require;sslinline=true"},
		},
		{
			name:    "url inline flag with an escaped or other-case name",
			in:      "postgres://db.example.test/appdb?ssl%69nline=true&SSL_ROOT_CERT=x&SSLCert=FAKEcertCase&ssl-rootcert=FAKErootCase",
			secrets: []string{"FAKEcertCase", "FAKErootCase"},
			keep:    []string{"db.example.test/appdb"},
		},
		{
			name:    "url inline flag with any value",
			in:      "postgres://db.example.test/appdb?sslinline=false&sslcert=FAKEcertFalse",
			secrets: []string{"FAKEcertFalse"},
			keep:    []string{"db.example.test/appdb", "sslinline=false"},
		},
		{
			name:    "url PEM root cert without the inline flag",
			in:      "postgres://db.example.test/appdb?sslmode=verify-full&sslrootcert=" + pemCertURL,
			secrets: []string{"FAKEinlineCertBody", "BEGIN"},
			keep:    []string{"db.example.test/appdb", "sslmode=verify-full", "sslrootcert="},
		},
		{
			name:    "url PEM with escaped dashes",
			in:      "postgres://db.example.test/appdb?sslcert=%2D%2D%2D%2D%2DBEGIN%20CERTIFICATE%2D%2D%2D%2D%2D%0AFAKEescapedPEM",
			secrets: []string{"FAKEescapedPEM", "BEGIN"},
			keep:    []string{"db.example.test/appdb"},
		},
		{
			name:    "url PEM under another key",
			in:      "postgres://db.example.test/appdb?application_name=app&tlsdata=" + pemKeyURL,
			secrets: []string{"FAKEinlineKeyMaterial", "BEGIN"},
			keep:    []string{"db.example.test/appdb", "application_name=app"},
		},
		{
			name:    "url key path is secret",
			in:      "postgres://db.example.test/appdb?sslmode=require&sslkey=/etc/FAKEkeyPath.pem",
			secrets: []string{"FAKEkeyPath"},
			keep:    []string{"db.example.test/appdb", "sslmode=require", "sslkey="},
		},
		{
			name: "url cert paths stay without the inline flag",
			in:   "postgres://db.example.test/appdb?sslcert=/etc/client.crt&sslrootcert=/etc/root.crt&sslkeylogfile=/tmp/keys.log",
			keep: []string{"sslcert=/etc/client.crt", "sslrootcert=/etc/root.crt", "sslkeylogfile=/tmp/keys.log"},
		},

		// Key/value form.
		{
			name:    "key/value PEM private key",
			in:      "host=db.example.test sslmode=require sslkey='" + pemKeyKV + "' dbname=appdb",
			secrets: []string{"FAKEkvKeyMaterial", "BEGIN", "PRIVATE"},
			keep:    []string{"host=db.example.test", "sslmode=require", "sslkey=", "dbname=appdb"},
		},
		{
			name:    "key/value PEM cert and root cert",
			in:      "host=db.example.test sslcert='" + pemCertKV + "' sslrootcert='" + pemCertKV + "' dbname=appdb",
			secrets: []string{"FAKEkvCertBody", "BEGIN"},
			keep:    []string{"host=db.example.test", "sslcert=", "sslrootcert=", "dbname=appdb"},
		},
		{
			name:    "key/value key path is secret",
			in:      "host=db.example.test sslkey=/etc/FAKEkvKeyPath.pem dbname=appdb",
			secrets: []string{"FAKEkvKeyPath"},
			keep:    []string{"host=db.example.test", "sslkey=", "dbname=appdb"},
		},
		{
			name: "key/value cert paths stay",
			in:   "host=db.example.test sslcert=/etc/client.crt sslrootcert=/etc/root.crt dbname=appdb",
			keep: []string{"sslcert=/etc/client.crt", "sslrootcert=/etc/root.crt"},
		},
		{
			// "sslinline" is not a libpq keyword, so the string is not
			// classified.
			name:    "key/value with the inline flag gives the placeholder",
			in:      "host=db.example.test sslinline=true sslcert=FAKEkvInlineCert sslkey='" + pemKeyKV + "'",
			secrets: []string{"FAKEkvInlineCert", "FAKEkvKeyMaterial", "db.example.test"},
			keep:    []string{UnparsableDSN},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { checkRedacted(t, tc) })
	}
}

// TestIsSecretKeySSLKey checks that the client key parameter is secret in
// each spelling.
func TestIsSecretKeySSLKey(t *testing.T) {
	for _, k := range []string{"sslkey", "SSLKey", "ssl_key", "ssl-key"} {
		if !isSecretKey(k) {
			t.Errorf("isSecretKey(%q) = false, want true", k)
		}
	}
}
