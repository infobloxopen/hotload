package internal

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
)

func TestRedactError(t *testing.T) {
	sentinel := errors.New("sentinel")

	_, parseErr := url.Parse("postgres://alice:FAKEhead%zzFAKEtail@db.example.test/appdb")
	if parseErr == nil {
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

	if RedactError(nil, "postgres://alice:FAKEpwSecret@db.example.test/appdb") != nil {
		t.Errorf("RedactError(nil) is not nil")
	}
}
