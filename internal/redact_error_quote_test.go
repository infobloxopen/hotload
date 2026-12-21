package internal

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// TestRedactErrorQuotedForms checks messages that quote the DSN or a
// secret with %q. The quoted text differs from the raw text when it has a
// backslash, a double quote or a control character.
func TestRedactErrorQuotedForms(t *testing.T) {
	sentinel := errors.New("sentinel")
	cases := []struct {
		name   string
		err    error
		dsn    string
		absent []string
	}{
		{
			name:   "URL password with a backslash, quoted by the driver",
			err:    fmt.Errorf(`missing "=" after %q in connection info string: %w`, "FAKEa b'c\\dTAIL", sentinel),
			dsn:    "postgres://alice:FAKEa b'c\\dTAIL@db.example.test/appdb",
			absent: []string{"FAKEa", "dTAIL"},
		},
		{
			name:   "whole DSN with a backslash, quoted",
			err:    fmt.Errorf("parse %q: %w", `alice:FAKE000\@tcp(db.example.test:3306)/app?parseTime=true`, sentinel),
			dsn:    `alice:FAKE000\@tcp(db.example.test:3306)/app?parseTime=true`,
			absent: []string{"FAKE000"},
		},
		{
			name:   "whole key/value DSN with a double quote, quoted",
			err:    fmt.Errorf("cannot parse %q: %w", `host=db.example.test password=FAKE"dq"Secret`, sentinel),
			dsn:    `host=db.example.test password=FAKE"dq"Secret`,
			absent: []string{"FAKE", "dq", "Secret"},
		},
		{
			name:   "query password with a double quote, quoted",
			err:    fmt.Errorf("bad option %q: %w", `FAKEq"uoteSecret`, sentinel),
			dsn:    `postgres://db.example.test/appdb?password=FAKEq"uoteSecret`,
			absent: []string{"FAKEq", "uoteSecret"},
		},
		{
			name:   "key/value password with a tab, quoted",
			err:    fmt.Errorf("bad password %q: %w", "FAKEtab\tSecret", sentinel),
			dsn:    "host=db.example.test password='FAKEtab\tSecret' dbname=appdb",
			absent: []string{"FAKEtab", "Secret"},
		},
		{
			name:   "non-ASCII password, quoted with %+q",
			err:    fmt.Errorf("bad password %+q: %w", "FAKEpässSecret", sentinel),
			dsn:    "postgres://alice:FAKEpässSecret@db.example.test/appdb",
			absent: []string{"FAKEp", "ssSecret"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactError(tc.err, tc.dsn)
			for _, s := range tc.absent {
				if strings.Contains(got.Error(), s) {
					t.Errorf("RedactError() = %q: contains secret %q", got.Error(), s)
				}
			}
			if !errors.Is(got, sentinel) {
				t.Errorf("RedactError() lost the error chain")
			}
		})
	}
}
