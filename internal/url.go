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
//     An unquoted value that contains "=" or ";" (for example pairs
//     separated by ";", as in "server=h;password=p") does not tokenize.
//
// In both forms, a value that holds its own sensitive "key=value" pair
// (for example options='-c password=p') is redacted too.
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

// secretKeyParts are the parts of a parameter or key name that mark its
// value as a secret ("password", "db_password", "passphrase", "Pwd",
// "privateKey", "client_secret", "api_token", "credentials", ...).
var secretKeyParts = []string{"pass", "pwd", "secret", "token", "key", "credential"}

// isSecretKey reports whether the value of a parameter or key must not be
// logged. It matches parts of the name, so that it also catches names that
// it does not know. Only the exact libpq names "passfile" and "sslkey",
// whose values are file paths, are kept.
func isSecretKey(key string) bool {
	k := strings.ToLower(key)
	switch k {
	case "passfile", "sslkey":
		return false
	}
	for _, p := range secretKeyParts {
		if strings.Contains(k, p) {
			return true
		}
	}
	return false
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
// characters without percent-encoding. An "@" is also legal in a query
// value, where url.Parse and the drivers read it as part of the value.
// When the last "@" can be read in that way (see atMayBeInQuery), the
// result is the placeholder.
func redactURLForm(dsn, prefix string) string {
	scheme := strings.TrimSuffix(prefix, "//")
	rest := dsn[len(prefix):]

	username, password := "", ""
	if at := strings.LastIndex(rest, "@"); at >= 0 {
		if atMayBeInQuery(rest, at) {
			return scheme + "//" + UnparsableRedacted
		}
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

// standardQuery returns the raw query of rest (the input after
// "scheme://") as url.Parse finds it: the text after the first "?" and
// before the next "#". The query is empty if a "#" comes before the first
// "?". It also returns the index of the first "?" and the end of the query.
func standardQuery(rest string) (query string, start, end int, ok bool) {
	q := strings.IndexByte(rest, '?')
	if q < 0 {
		return "", 0, 0, false
	}
	if h := strings.IndexByte(rest, '#'); h >= 0 && h < q {
		return "", 0, 0, false
	}
	end = len(rest)
	if h := strings.IndexByte(rest[q:], '#'); h >= 0 {
		end = q + h
	}
	return rest[q+1 : end], q, end, true
}

// atMayBeInQuery reports whether the "@" at index at of rest (the input
// after "scheme://") can be a part of the query or of the fragment after
// it, as url.Parse reads the input. Then the text after the "@" can be the
// end of a secret and must not be logged as the host. This is true when
// url.Parse finds a query (a "?" before any "#"), the "@" is after the
// "?", and:
//
//   - the query has a sensitive key (see isSecretKey), or
//   - the "@" is in the value of a query parameter, or
//   - the "@" is in the fragment after the query.
//
// A password with a raw "#", or with a raw "?" and no "=" after it, is
// still read as a password, because no other reading has a secret after
// the "@".
func atMayBeInQuery(rest string, at int) bool {
	query, q, end, ok := standardQuery(rest)
	if !ok || at < q {
		return false
	}
	for _, s := range splitQuery(query) {
		if s.secret() {
			return true
		}
	}
	if at >= end {
		return true
	}
	segStart := q + 1 + strings.LastIndexAny(rest[q+1:at], "&;") + 1
	return strings.Contains(rest[segStart:at], "=")
}

// querySeg is one parameter of a raw query.
type querySeg struct {
	rawKey string // the key as in the input
	key    string // the decoded key ("" if keyErr)
	keyErr bool   // the key is not a valid query escape
	hasVal bool   // the parameter has an "="
	rawVal string // the value as in the input
	sep    byte   // the separator after the parameter, 0 at the end
}

// secret reports whether the value of the parameter must not be logged.
func (s querySeg) secret() bool {
	return s.hasVal && (isSecretKey(s.key) || isSecretKey(s.rawKey))
}

// splitQuery splits a raw query at "&" and ";". The value of a sensitive
// key (see isSecretKey) ends only at the next "&": url.ParseQuery does
// not accept a ";" in a parameter, so a raw ";" in a secret is a part of
// the secret that the user wrote, not a separator.
func splitQuery(rawQuery string) []querySeg {
	var segs []querySeg
	start := 0
	for {
		end := indexAnyOrLen(rawQuery, start, "&;")
		s := querySeg{rawKey: rawQuery[start:end]}
		if eq := strings.IndexByte(rawQuery[start:end], '='); eq >= 0 {
			s.rawKey = rawQuery[start : start+eq]
			s.hasVal = true
			if k, err := url.QueryUnescape(s.rawKey); err == nil {
				s.key = k
			} else {
				s.keyErr = true
			}
			if s.keyErr || s.secret() {
				end = indexAnyOrLen(rawQuery, start, "&")
			}
			s.rawVal = rawQuery[start+eq+1 : end]
		}
		if end >= len(rawQuery) {
			return append(segs, s)
		}
		s.sep = rawQuery[end]
		segs = append(segs, s)
		start = end + 1
	}
}

// indexAnyOrLen returns the index of the first byte of chars in s at or
// after from, or len(s) if there is none.
func indexAnyOrLen(s string, from int, chars string) int {
	if i := strings.IndexAny(s[from:], chars); i >= 0 {
		return from + i
	}
	return len(s)
}

// queryValue decodes a raw query value, or returns it unchanged when it is
// not a valid escape sequence.
func queryValue(raw string) string {
	if v, err := url.QueryUnescape(raw); err == nil {
		return v
	}
	return raw
}

// redactQuery redacts the sensitive values of a raw query. It keeps the
// order and the separators ("&" and ";") of the input, and does not
// re-encode the values that it keeps.
func redactQuery(rawQuery string) (string, bool) {
	var b strings.Builder
	for _, s := range splitQuery(rawQuery) {
		b.WriteString(s.rawKey)
		if s.hasVal {
			if s.keyErr {
				return "", false
			}
			b.WriteByte('=')
			switch {
			case s.secret():
				b.WriteString(url.QueryEscape(redactSecret(queryValue(s.rawVal))))
			case strings.EqualFold(s.key, "user"):
				b.WriteString(url.QueryEscape(redactUser(queryValue(s.rawVal))))
			case len(looseSecrets(queryValue(s.rawVal))) > 0:
				// A value that holds its own sensitive "key=value", for
				// example options=-c%20password%3Dp.
				b.WriteString(url.QueryEscape(redactSecret(queryValue(s.rawVal))))
			default:
				b.WriteString(s.rawVal)
			}
		}
		if s.sep != 0 {
			b.WriteByte(s.sep)
		}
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
				if c == '\'' || c == '=' || c == ';' {
					// A quote inside an unquoted value, or a second "=" or
					// a ";" (pairs separated by ";", as in
					// "server=h;user id=u;password=p", which this
					// tokenizer does not split).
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
		case len(looseSecrets(p.value)) > 0:
			// A value that holds its own sensitive "key=value", for
			// example options='-c password=p'.
			repl = redactSecret(p.value)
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

	userinfoPassword := func(userinfo string) {
		if colon := strings.Index(userinfo, ":"); colon >= 0 {
			raw := userinfo[colon+1:]
			add(raw, unescapeOrRaw(raw))
		}
	}
	querySecrets := func(rest string) {
		query, _, _, ok := standardQuery(rest)
		if !ok {
			return
		}
		for _, s := range splitQuery(query) {
			if !s.secret() {
				add(looseSecrets(queryValue(s.rawVal))...)
				continue
			}
			add(s.rawVal, queryValue(s.rawVal))
			if semi := strings.IndexByte(s.rawVal, ';'); semi >= 0 {
				// A parser that splits at ";" reads only this part.
				add(s.rawVal[:semi], queryValue(s.rawVal[:semi]))
			}
		}
	}

	if m := urlPrefixRe.FindString(dsn); m != "" {
		rest := dsn[len(m):]
		// The reading of RedactUrl: the userinfo ends at the last "@".
		if at := strings.LastIndex(rest, "@"); at >= 0 {
			userinfoPassword(rest[:at])
			querySecrets(rest[at+1:])
		}
		// The reading of url.Parse: the userinfo ends before the first
		// "/", "?" or "#", and an "@" after them is in the path, the
		// query or the fragment.
		authEnd := indexAnyOrLen(rest, 0, "/?#")
		if at := strings.LastIndex(rest[:authEnd], "@"); at >= 0 {
			userinfoPassword(rest[:at])
		}
		querySecrets(rest)
	} else if pairs, ok := tokenizeKeyValue(dsn); ok {
		for _, p := range pairs {
			if isSecretKey(p.key) {
				add(dsn[p.valStart:p.valEnd], p.value)
			} else {
				add(looseSecrets(p.value)...)
			}
		}
	}
	add(looseSecrets(dsn)...)
	return out
}

// looseKeyRe matches "key=" (with optional spaces around "=") at the start
// of the input or after a space, ";", "&" or "?".
var looseKeyRe = regexp.MustCompile(`(?:^|[\s;&?])([A-Za-z0-9_.-]+)[ \t]*=[ \t]*`)

// looseSecrets finds the values of sensitive keys in a connection string
// that does not tokenize, for example "server=h;user id=u;password=p" or
// a libpq string with an unquoted space in the password. The value of a
// key ends where the next "key=" starts. It returns the value and each
// part of it between spaces, quotes, ";" and "&", because an error
// message can quote one part only.
func looseSecrets(dsn string) []string {
	var out []string
	locs := looseKeyRe.FindAllStringSubmatchIndex(dsn, -1)
	for i, l := range locs {
		if !isSecretKey(dsn[l[2]:l[3]]) {
			continue
		}
		end := len(dsn)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		val := strings.TrimSpace(dsn[l[1]:end])
		out = append(out, val)
		out = append(out, strings.FieldsFunc(val, func(r rune) bool {
			return r == ';' || r == '&' || r == '\'' || r == '"' || r == ' ' ||
				r == '\t' || r == '\n' || r == '\r' || r == '\v' || r == '\f'
		})...)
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
