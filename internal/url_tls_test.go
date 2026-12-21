package internal

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// Fake PEM text for the TLS tests. It is not real key material.
const (
	fakePEMKeyURL  = "-----BEGIN%20PRIVATE%20KEY-----%0AFAKEinlineKeyMaterial%0A-----END%20PRIVATE%20KEY-----"
	fakePEMCertURL = "-----BEGIN%20CERTIFICATE-----%0AFAKEinlineCertBody%0A-----END%20CERTIFICATE-----"
	fakePEMKeyKV   = "-----BEGIN PRIVATE KEY-----\nFAKEkvKeyMaterial\n-----END PRIVATE KEY-----"
	fakePEMCertKV  = "-----BEGIN CERTIFICATE-----\nFAKEkvCertBody\n-----END CERTIFICATE-----"
)

// TestRedactUrlTLSMaterial checks the TLS parameters. With "sslinline",
// some drivers read sslcert, sslkey and sslrootcert as PEM text, not as
// file paths. A private key is a secret in both forms.
func TestRedactUrlTLSMaterial(t *testing.T) {
	cases := []redactCase{
		// URL form.
		{
			name:   "url inline private key",
			input:  "postgres://alice@db.example.test/appdb?sslmode=require&sslinline=true&sslkey=" + fakePEMKeyURL,
			absent: []string{"FAKEinlineKeyMaterial", "BEGIN", "PRIVATE"},
			keep:   []string{"@db.example.test/appdb", "sslmode=require", "sslinline=true", "sslkey="},
		},
		{
			name:   "url inline cert and root cert without PEM markers",
			input:  "postgres://db.example.test/appdb?sslinline=true&sslcert=FAKEinlineCert&sslrootcert=FAKEinlineRoot",
			absent: []string{"FAKEinlineCert", "FAKEinlineRoot"},
			keep:   []string{"db.example.test/appdb", "sslinline=true", "sslcert=", "sslrootcert="},
		},
		{
			name:   "url inline flag after the cert",
			input:  "postgres://db.example.test/appdb?sslcert=FAKEcertFirst&sslrootcert=FAKErootFirst&sslinline=1",
			absent: []string{"FAKEcertFirst", "FAKErootFirst"},
			keep:   []string{"db.example.test/appdb", "sslinline=1"},
		},
		{
			name:   "url inline flag in a semicolon pair",
			input:  "postgres://db.example.test/appdb?sslmode=require;sslinline=true&sslcert=FAKEcertSemi",
			absent: []string{"FAKEcertSemi"},
			keep:   []string{"db.example.test/appdb", "sslmode=require;sslinline=true"},
		},
		{
			name:   "url inline flag with an escaped or other-case name",
			input:  "postgres://db.example.test/appdb?ssl%69nline=true&SSLCert=FAKEcertCase&ssl-rootcert=FAKErootCase",
			absent: []string{"FAKEcertCase", "FAKErootCase"},
			keep:   []string{"db.example.test/appdb"},
		},
		{
			name:   "url inline flag with any value",
			input:  "postgres://db.example.test/appdb?sslinline=false&sslcert=FAKEcertFalse",
			absent: []string{"FAKEcertFalse"},
			keep:   []string{"db.example.test/appdb", "sslinline=false"},
		},
		{
			name:   "url PEM root cert without the inline flag",
			input:  "postgres://db.example.test/appdb?sslmode=verify-full&sslrootcert=" + fakePEMCertURL,
			absent: []string{"FAKEinlineCertBody", "BEGIN"},
			keep:   []string{"db.example.test/appdb", "sslmode=verify-full", "sslrootcert="},
		},
		{
			name:   "url PEM with escaped dashes",
			input:  "postgres://db.example.test/appdb?sslcert=%2D%2D%2D%2D%2DBEGIN%20CERTIFICATE%2D%2D%2D%2D%2D%0AFAKEescapedPEM",
			absent: []string{"FAKEescapedPEM", "BEGIN"},
			keep:   []string{"db.example.test/appdb"},
		},
		{
			name:   "url PEM under another key",
			input:  "postgres://db.example.test/appdb?application_name=app&tlsdata=" + fakePEMKeyURL,
			absent: []string{"FAKEinlineKeyMaterial", "BEGIN"},
			keep:   []string{"db.example.test/appdb", "application_name=app"},
		},
		{
			name:   "url key path is secret",
			input:  "postgres://db.example.test/appdb?sslmode=require&sslkey=/etc/FAKEkeyPath.pem",
			absent: []string{"FAKEkeyPath"},
			keep:   []string{"db.example.test/appdb", "sslmode=require", "sslkey="},
		},
		{
			name:  "url cert paths stay without the inline flag",
			input: "postgres://db.example.test/appdb?sslcert=/etc/client.crt&sslrootcert=/etc/root.crt",
			keep:  []string{"sslcert=/etc/client.crt", "sslrootcert=/etc/root.crt"},
		},

		// Key/value form.
		{
			name:   "key/value PEM private key",
			input:  "host=db.example.test sslmode=require sslkey='" + fakePEMKeyKV + "' dbname=appdb",
			absent: []string{"FAKEkvKeyMaterial", "BEGIN", "PRIVATE"},
			keep:   []string{"host=db.example.test", "sslmode=require", "sslkey=", "dbname=appdb"},
		},
		{
			name:   "key/value inline flag with a PEM private key",
			input:  "host=db.example.test user=alice sslinline=true sslkey='" + fakePEMKeyKV + "' dbname=appdb",
			absent: []string{"FAKEkvKeyMaterial", "BEGIN", "PRIVATE"},
			keep:   []string{"host=db.example.test", "sslinline=true", "sslkey=", "dbname=appdb"},
		},
		{
			name:   "key/value PEM cert and root cert",
			input:  "host=db.example.test sslcert='" + fakePEMCertKV + "' sslrootcert='" + fakePEMCertKV + "' dbname=appdb",
			absent: []string{"FAKEkvCertBody", "BEGIN"},
			keep:   []string{"host=db.example.test", "sslcert=", "sslrootcert=", "dbname=appdb"},
		},
		{
			name:   "key/value inline cert and root cert without PEM markers",
			input:  "host=db.example.test sslcert=FAKEkvInlineCert sslrootcert=FAKEkvInlineRoot sslinline=true dbname=appdb",
			absent: []string{"FAKEkvInlineCert", "FAKEkvInlineRoot"},
			keep:   []string{"host=db.example.test", "sslinline=true", "dbname=appdb"},
		},
		{
			name:   "key/value key path is secret",
			input:  "host=db.example.test sslkey=/etc/FAKEkvKeyPath.pem dbname=appdb",
			absent: []string{"FAKEkvKeyPath"},
			keep:   []string{"host=db.example.test", "sslkey=", "dbname=appdb"},
		},
		{
			name:  "key/value cert paths stay without the inline flag",
			input: "host=db.example.test sslcert=/etc/client.crt sslrootcert=/etc/root.crt dbname=appdb",
			keep:  []string{"sslcert=/etc/client.crt", "sslrootcert=/etc/root.crt"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { checkRedact(t, tc) })
	}
}

// TestRedactErrorTLSMaterial checks that RedactError also removes the TLS
// key material of a DSN from an error message.
func TestRedactErrorTLSMaterial(t *testing.T) {
	sentinel := errors.New("sentinel")
	kvDSN := "host=db.example.test sslinline=true sslkey='" + fakePEMKeyKV + "' dbname=appdb"
	urlDSN := "postgres://db.example.test/appdb?sslinline=true&sslkey=" + fakePEMKeyURL
	cases := []struct {
		name string
		err  error
		dsn  string
	}{
		{"key/value PEM in the message", fmt.Errorf("bad key %s: %w", fakePEMKeyKV, sentinel), kvDSN},
		{"key/value PEM quoted with %q", fmt.Errorf("bad key %q: %w", fakePEMKeyKV, sentinel), kvDSN},
		{"key/value PEM body line only", fmt.Errorf("bad key line %s: %w", "FAKEkvKeyMaterial", sentinel), kvDSN},
		{"url PEM decoded in the message", fmt.Errorf("bad key %s: %w", strings.ReplaceAll(strings.ReplaceAll(fakePEMKeyURL, "%20", " "), "%0A", "\n"), sentinel), urlDSN},
		{"url PEM encoded in the message", fmt.Errorf("bad key %s: %w", fakePEMKeyURL, sentinel), urlDSN},
		{"url inline cert in the message", fmt.Errorf("bad cert %s: %w", "FAKEurlInlineCert", sentinel), "postgres://db.example.test/appdb?sslinline=true&sslcert=FAKEurlInlineCert"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactError(tc.err, tc.dsn).Error()
			for _, s := range []string{"FAKEkvKeyMaterial", "FAKEinlineKeyMaterial", "FAKEurlInlineCert"} {
				if strings.Contains(got, s) {
					t.Errorf("RedactError() = %q: contains secret %q", got, s)
				}
			}
		})
	}
}
