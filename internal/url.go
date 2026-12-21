package internal

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
)

var (
	rss SecretSink
)

func init() {
	rss = NewRandomSecretSink(20)
}

const (
	redactStr = "---"

	// UnparsableRedacted replaces a connection string that RedactUrl
	// cannot classify. It keeps no byte of the input.
	UnparsableRedacted = "<unparsable dsn redacted>"
)

var (
	// urlPrefixRe matches "scheme://" or a scheme-relative "//" prefix.
	urlPrefixRe = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9+.-]*:)?//`)

	// kvKeyRe matches a key of a key/value connection string.
	kvKeyRe = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

	// hostRe matches the host part of a URL-form connection string: an
	// optional host name or bracketed IP address, an optional port, and
	// more of these after commas (libpq accepts a list of hosts).
	hostRe = regexp.MustCompile(`^(\[[0-9A-Za-z:.%]+\]|[A-Za-z0-9._~%-]+)?(:[0-9]*)?(,(\[[0-9A-Za-z:.%]+\]|[A-Za-z0-9._~%-]+)?(:[0-9]*)?)*$`)

	// barePathRe matches the plain words that RedactUrl passes through
	// unchanged (for example "qwerty"). Any other input that is neither
	// a URL nor a key/value connection string is replaced.
	barePathRe = regexp.MustCompile(`^[A-Za-z0-9._~/-]*$`)
)

// RedactUrl redacts the credentials of a connection string, so that the
// result can be logged. It supports these forms:
//
//   - URL form ("postgres://user:pass@host:5432/db?sslmode=disable"):
//     the user becomes its first and last character around "---", the
//     password becomes a random token, and sensitive query parameters
//     (see isSecretKey) get a random token.
//   - Key/value form ("host=h port=5432 user=u password=p dbname=d"),
//     with single-quoted values and backslash escapes: the user and the
//     sensitive values are redacted the same way; other pairs are kept.
//
// RedactUrl fails closed: when it cannot classify or tokenize the input,
// it returns UnparsableRedacted (with the URL scheme, if one is known)
// and no other part of the input.
func RedactUrl(dsnUrl string) string {
	dsn := strings.TrimSpace(dsnUrl)

	if m := urlPrefixRe.FindString(dsn); m != "" {
		return redactURLForm(dsn, m)
	}
	if pairs, ok := tokenizeKeyValue(dsn); ok {
		return redactKeyValue(dsn, pairs)
	}
	if strings.Contains(dsn, "=") {
		// Looks like key/value pairs or a query, but does not tokenize.
		return UnparsableRedacted
	}
	return redactBarePath(dsn)
}

// redactUser keeps the first and last character of a user name.
func redactUser(username string) string {
	if len(username) <= 0 {
		username = "user"
	}
	return username[0:1] + redactStr + username[len(username)-1:]
}

// redactSecret replaces a secret with a random token that stays the same
// for the same secret, so that a change of secret is visible in logs.
func redactSecret(secret string) string {
	token, err := rss.Add(secret)
	if err != nil {
		// Ignore error and return fake blanked out secret
		return redactStr
	}
	return token
}

// isSecretKey reports whether the value of a parameter or key must not be
// logged.
func isSecretKey(key string) bool {
	k := strings.ToLower(key)
	switch k {
	case "password", "pass", "passwd", "pwd", "sslpassword":
		return true
	}
	return strings.Contains(k, "secret") || strings.Contains(k, "token")
}

// unescapeOrRaw decodes percent escapes, or returns the input unchanged
// when it is not a valid escape sequence.
func unescapeOrRaw(s string) string {
	if u, err := url.PathUnescape(s); err == nil {
		return u
	}
	return s
}

// redactURLForm redacts a URL-form connection string. prefix is the
// "scheme://" (or "//") part at the start of dsn.
//
// The userinfo ends at the LAST "@" of the input, not at the first "/",
// "?" or "#" as url.Parse assumes: a password may contain these
// characters without percent-encoding. When a query value contains "@",
// this hides the host too, which is safe.
func redactURLForm(dsn, prefix string) string {
	scheme := strings.TrimSuffix(prefix, "//")
	rest := dsn[len(prefix):]

	username, password := "", ""
	if at := strings.LastIndex(rest, "@"); at >= 0 {
		userinfo := rest[:at]
		rest = rest[at+1:]
		if colon := strings.Index(userinfo, ":"); colon >= 0 {
			username = unescapeOrRaw(userinfo[:colon])
			password = unescapeOrRaw(userinfo[colon+1:])
		} else {
			username = unescapeOrRaw(userinfo)
		}
	}

	// A host that is not a plain host list means that the split above
	// did not find the real end of the userinfo (for example, an "@" in a
	// query value). Do not guess.
	uri, err := url.Parse(prefix + rest)
	if err != nil || uri.Opaque != "" || uri.User != nil || !hostRe.MatchString(uri.Host) {
		return scheme + "//" + UnparsableRedacted
	}

	if len(password) <= 0 {
		password = "password"
	}
	uri.User = url.UserPassword(redactUser(username), redactSecret(password))

	if uri.RawQuery != "" {
		q, ok := redactQuery(uri.RawQuery)
		if !ok {
			return scheme + "//" + UnparsableRedacted
		}
		uri.RawQuery = q
	}
	if uri.Fragment != "" || uri.RawFragment != "" {
		// A connection string has no use for a fragment.
		uri.Fragment, uri.RawFragment = redactStr, ""
	}
	return uri.String()
}

// redactQuery redacts the sensitive values of a raw query. It keeps the
// order and the separators ("&" and ";") of the input, and does not
// re-encode the values that it keeps.
func redactQuery(rawQuery string) (string, bool) {
	var b strings.Builder
	start := 0
	for i := 0; i <= len(rawQuery); i++ {
		if i < len(rawQuery) && rawQuery[i] != '&' && rawQuery[i] != ';' {
			continue
		}
		seg := rawQuery[start:i]
		if eq := strings.Index(seg, "="); eq >= 0 {
			key, err := url.QueryUnescape(seg[:eq])
			if err != nil {
				return "", false
			}
			switch {
			case isSecretKey(key):
				val := seg[eq+1:]
				if v, err := url.QueryUnescape(val); err == nil {
					val = v
				}
				seg = seg[:eq+1] + url.QueryEscape(redactSecret(val))
			case strings.EqualFold(key, "user"):
				val := seg[eq+1:]
				if v, err := url.QueryUnescape(val); err == nil {
					val = v
				}
				seg = seg[:eq+1] + url.QueryEscape(redactUser(val))
			}
		}
		b.WriteString(seg)
		if i < len(rawQuery) {
			b.WriteByte(rawQuery[i])
		}
		start = i + 1
	}
	return b.String(), true
}

// kvPair is one key=value pair of a key/value connection string.
// valStart and valEnd are the byte offsets of the raw value (with its
// quotes, if any) in the input; value is the decoded value.
type kvPair struct {
	key      string
	value    string
	valStart int
	valEnd   int
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f'
}

// tokenizeKeyValue splits a libpq-style key/value connection string
// ("key=value key2='quoted \' value'"). It returns false if the input
// is not entirely made of such pairs, or if a quote or an escape is not
// terminated.
func tokenizeKeyValue(s string) ([]kvPair, bool) {
	var pairs []kvPair
	i := 0
	for {
		for i < len(s) && isSpace(s[i]) {
			i++
		}
		if i >= len(s) {
			break
		}

		// key, then optional spaces, "=", optional spaces
		keyStart := i
		for i < len(s) && s[i] != '=' && !isSpace(s[i]) {
			i++
		}
		key := s[keyStart:i]
		if !kvKeyRe.MatchString(key) {
			return nil, false
		}
		for i < len(s) && isSpace(s[i]) {
			i++
		}
		if i >= len(s) || s[i] != '=' {
			return nil, false
		}
		i++
		for i < len(s) && isSpace(s[i]) {
			i++
		}

		// value
		valStart := i
		var val strings.Builder
		if i < len(s) && s[i] == '\'' {
			i++
			closed := false
			for i < len(s) {
				c := s[i]
				if c == '\\' {
					if i+1 >= len(s) {
						return nil, false
					}
					val.WriteByte(s[i+1])
					i += 2
					continue
				}
				if c == '\'' {
					closed = true
					i++
					break
				}
				val.WriteByte(c)
				i++
			}
			if !closed {
				return nil, false
			}
			if i < len(s) && !isSpace(s[i]) {
				// text right after the closing quote
				return nil, false
			}
		} else {
			for i < len(s) && !isSpace(s[i]) {
				c := s[i]
				if c == '\'' {
					// a quote inside an unquoted value
					return nil, false
				}
				if c == '\\' {
					if i+1 >= len(s) {
						return nil, false
					}
					val.WriteByte(s[i+1])
					i += 2
					continue
				}
				val.WriteByte(c)
				i++
			}
		}
		pairs = append(pairs, kvPair{key: key, value: val.String(), valStart: valStart, valEnd: i})
	}
	return pairs, len(pairs) > 0
}

// redactKeyValue replaces the values of the user and of the sensitive
// keys. It copies all other bytes of the input as they are.
func redactKeyValue(s string, pairs []kvPair) string {
	var b strings.Builder
	last := 0
	for _, p := range pairs {
		var repl string
		switch {
		case isSecretKey(p.key):
			repl = redactSecret(p.value)
		case strings.EqualFold(p.key, "user"):
			repl = redactUser(p.value)
		default:
			continue
		}
		b.WriteString(s[last:p.valStart])
		b.WriteString(quoteKeyValue(repl))
		last = p.valEnd
	}
	b.WriteString(s[last:])
	return b.String()
}

// quoteKeyValue quotes a value for a key/value connection string if it
// is empty or contains a space, a quote or a backslash.
func quoteKeyValue(v string) string {
	if v != "" && !strings.ContainsAny(v, " \t\n\r\v\f'\\") {
		return v
	}
	r := strings.NewReplacer(`\`, `\\`, `'`, `\'`)
	return "'" + r.Replace(v) + "'"
}

// redactBarePath handles an input that is neither a URL with "//" nor a
// key/value connection string. Only a plain word or path (letters,
// digits and "._~/-") is accepted; it gets the same output as before
// ("qwerty" -> "//u---r:<token>@qwerty"). Anything else, for example
// "user:secret@host" or "user:secret@tcp(host)/db", is replaced.
func redactBarePath(dsn string) string {
	if !barePathRe.MatchString(dsn) {
		return UnparsableRedacted
	}
	uri, err := url.Parse(dsn)
	if err != nil || uri.Scheme != "" || uri.Opaque != "" || uri.User != nil || uri.Host != "" {
		return UnparsableRedacted
	}
	uri.User = url.UserPassword(redactUser(""), redactSecret("password"))
	return uri.String()
}

// secretsOf returns the secret values of a connection string, decoded and
// raw, for use by RedactError.
func secretsOf(dsn string) []string {
	dsn = strings.TrimSpace(dsn)
	var out []string
	add := func(vals ...string) {
		for _, v := range vals {
			if v != "" {
				out = append(out, v)
			}
		}
	}

	if m := urlPrefixRe.FindString(dsn); m != "" {
		rest := dsn[len(m):]
		if at := strings.LastIndex(rest, "@"); at >= 0 {
			userinfo := rest[:at]
			if colon := strings.Index(userinfo, ":"); colon >= 0 {
				raw := userinfo[colon+1:]
				add(raw, unescapeOrRaw(raw))
			}
			rest = rest[at+1:]
		}
		if q := strings.Index(rest, "?"); q >= 0 {
			query := rest[q+1:]
			if h := strings.Index(query, "#"); h >= 0 {
				query = query[:h]
			}
			for _, seg := range strings.FieldsFunc(query, func(r rune) bool { return r == '&' || r == ';' }) {
				if eq := strings.Index(seg, "="); eq >= 0 && isSecretKey(unescapeOrRaw(seg[:eq])) {
					raw := seg[eq+1:]
					dec, err := url.QueryUnescape(raw)
					if err != nil {
						dec = raw
					}
					add(raw, dec)
				}
			}
		}
		return out
	}
	if pairs, ok := tokenizeKeyValue(dsn); ok {
		for _, p := range pairs {
			if isSecretKey(p.key) {
				add(dsn[p.valStart:p.valEnd], p.value)
			}
		}
	}
	return out
}

// minSecretLen is the shortest secret that RedactError searches for in an
// error message. A shorter secret would match ordinary words of the
// message.
const minSecretLen = 4

// redactedError carries a message from which the connection string and
// its secrets were removed. Unwrap gives the original error, so that
// errors.Is and errors.As keep working.
type redactedError struct {
	msg string
	err error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.err }

// RedactError returns err unchanged if its message does not contain the
// connection string dsn or one of its secrets. Otherwise it returns an
// error with the same chain (errors.Is, errors.As) and a message in which
// dsn is replaced by RedactUrl(dsn) and each secret by "---".
//
// A *url.Error for dsn can also quote parts of the input in its inner
// error (for example `invalid port ":12" after host`). Such an inner
// message is replaced as a whole; one without quotes is kept.
func RedactError(err error, dsn string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	changed := false

	var uerr *url.Error
	if dsn != "" && errors.As(err, &uerr) && (uerr.URL == dsn || uerr.URL == strings.TrimSpace(dsn)) {
		reason := "invalid connection string"
		if uerr.Err != nil && !strings.Contains(uerr.Err.Error(), `"`) {
			// A reason without a quoted part of the input (for example
			// "missing protocol scheme") is safe to keep.
			reason = uerr.Err.Error()
		}
		msg = uerr.Op + " " + RedactUrl(dsn) + ": " + reason
		changed = true
	}
	if len(dsn) >= minSecretLen && strings.Contains(msg, dsn) {
		msg = strings.ReplaceAll(msg, dsn, RedactUrl(dsn))
		changed = true
	}
	for _, s := range secretsOf(dsn) {
		if len(s) >= minSecretLen && strings.Contains(msg, s) {
			msg = strings.ReplaceAll(msg, s, redactStr)
			changed = true
		}
	}
	if !changed {
		return err
	}
	return &redactedError{msg: msg, err: err}
}
