package internal

import (
	"errors"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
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
//     (see valueSecret) get a random token.
//   - Key/value form ("host=h port=5432 user=u password=p dbname=d"),
//     with single-quoted values and backslash escapes: the user and the
//     sensitive values are redacted the same way; other pairs are kept.
//     An unquoted value that contains "=" or ";" (for example pairs
//     separated by ";", as in "server=h;password=p") does not tokenize.
//
// In both forms, a value that holds its own sensitive "key=value" pair
// (for example options='-c password=p') is redacted too. TLS key material
// is a secret: the value of sslkey, a value with PEM text under any key,
// and the values of sslcert and sslrootcert when the "sslinline"
// parameter is present.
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
// "privateKey", "sslkey", "client_secret", "api_token", "credentials",
// "X-Amz-Signature", ...).
var secretKeyParts = []string{"pass", "pwd", "secret", "token", "key", "credential", "signature"}

// secretKeyNames are short names that mark a value as a secret only as a
// whole name, because as a part they also match ordinary names (for
// example "auth" in "authority").
var secretKeyNames = []string{"pw", "sig", "auth"}

// normalizeKey makes a parameter name lower case and removes "_" and "-".
func normalizeKey(key string) string {
	return strings.NewReplacer("_", "", "-", "").Replace(strings.ToLower(key))
}

// isSecretKey reports whether the value of a parameter or key must not be
// logged. It matches parts of the name, so that it also catches names that
// it does not know. The match ignores case, "_" and "-". Only the exact
// libpq name "passfile", whose value is a file path, is kept. The client
// key parameter "sslkey" is secret: its value can be a file path or, with
// "sslinline", the private key itself.
func isSecretKey(key string) bool {
	if strings.ToLower(key) == "passfile" {
		return false
	}
	k := normalizeKey(key)
	for _, n := range secretKeyNames {
		if k == n {
			return true
		}
	}
	for _, p := range secretKeyParts {
		if strings.Contains(k, p) {
			return true
		}
	}
	return false
}

// isInlineFlag reports whether key is the "sslinline" parameter. With this
// parameter, with any value, some drivers read sslcert, sslkey and
// sslrootcert as PEM text, not as file paths.
func isInlineFlag(key string) bool {
	return normalizeKey(key) == "sslinline"
}

// valueSecret reports whether the value of a parameter can be a secret:
// the key is secret (see isSecretKey), the value holds PEM text, or the
// key names a certificate and inline is true (see isInlineFlag).
func valueSecret(key, value string, inline bool) bool {
	if isSecretKey(key) || looksLikePEM(value) {
		return true
	}
	if inline {
		switch normalizeKey(key) {
		case "sslcert", "sslrootcert":
			return true
		}
	}
	return false
}

// looksLikePEM reports whether s holds a PEM boundary line, such as
// "-----BEGIN PRIVATE KEY-----". A value with PEM text is a key or a
// certificate, not a file path.
func looksLikePEM(s string) bool {
	return strings.Contains(strings.ToUpper(s), "-----BEGIN")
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

// secret reports whether the key of the parameter marks its value as a
// secret. It does not look at the value: splitQuery uses it to find where
// the value ends.
func (s querySeg) secret() bool {
	return s.hasVal && (isSecretKey(s.key) || isSecretKey(s.rawKey))
}

// secretValue reports whether the value of the parameter must not be
// logged: the key is secret, or the value is secret by the rules of
// valueSecret (decoded or raw). inline tells if the query has the
// "sslinline" parameter (see hasInlineFlag).
func (s querySeg) secretValue(inline bool) bool {
	if !s.hasVal {
		return false
	}
	return s.secret() || valueSecret(s.key, queryValue(s.rawVal), inline) || looksLikePEM(s.rawVal)
}

// hasInlineFlag reports whether a query has the "sslinline" parameter,
// with any value. A key that does not decode counts as the flag.
func hasInlineFlag(segs []querySeg) bool {
	for _, s := range segs {
		if s.keyErr || isInlineFlag(s.key) || isInlineFlag(s.rawKey) {
			return true
		}
	}
	return false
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
	segs := splitQuery(rawQuery)
	inline := hasInlineFlag(segs)
	for _, s := range segs {
		b.WriteString(s.rawKey)
		if s.hasVal {
			if s.keyErr {
				return "", false
			}
			b.WriteByte('=')
			switch {
			case s.secretValue(inline):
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

// kvHasInlineFlag reports whether a key/value connection string has the
// "sslinline" parameter, with any value (see isInlineFlag).
func kvHasInlineFlag(pairs []kvPair) bool {
	for _, p := range pairs {
		if isInlineFlag(p.key) {
			return true
		}
	}
	return false
}

// redactKeyValue replaces the values of the user and of the sensitive
// keys (see valueSecret). It copies all other bytes of the input as they
// are.
func redactKeyValue(s string, pairs []kvPair) string {
	var b strings.Builder
	last := 0
	inline := kvHasInlineFlag(pairs)
	for _, p := range pairs {
		var repl string
		switch {
		case valueSecret(p.key, p.value, inline):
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
	// add adds each value. A decoded value can hold a byte that is not
	// valid UTF-8 (from an escape such as "%E8"). A driver that reads its
	// input rune by rune, as lib/pq does, changes each such byte to
	// U+FFFD, so the value is also added in that form, and in the form
	// with one U+FFFD for each run of such bytes.
	add := func(vals ...string) {
		for _, v := range vals {
			if v == "" {
				continue
			}
			out = append(out, v)
			if !utf8.ValidString(v) {
				out = append(out, string([]rune(v)), strings.ToValidUTF8(v, string(utf8.RuneError)))
			}
		}
	}

	// addValue adds a secret value, raw and decoded. A value with PEM text
	// also adds each of its lines, because a message can quote one line.
	addValue := func(raw, decoded string) {
		add(raw, decoded)
		if looksLikePEM(decoded) {
			add(strings.FieldsFunc(decoded, func(r rune) bool { return r == '\n' || r == '\r' })...)
		}
	}

	userinfoPassword := func(userinfo string) {
		if colon := strings.Index(userinfo, ":"); colon >= 0 {
			raw := userinfo[colon+1:]
			add(raw, unescapeOrRaw(raw))
			if end := strings.IndexAny(raw, "/?#"); end >= 0 {
				// url.Parse ends the host at the first "/", "?" or "#",
				// so its error quotes only this part of the password
				// (for example `invalid port ":part" after host`).
				add(raw[:end], unescapeOrRaw(raw[:end]))
			}
			add(passwordPieces(raw)...)
		}
	}
	querySecrets := func(rest string) {
		query, _, _, ok := standardQuery(rest)
		if !ok {
			return
		}
		segs := splitQuery(query)
		inline := hasInlineFlag(segs)
		for _, s := range segs {
			if !s.secretValue(inline) {
				add(looseSecrets(queryValue(s.rawVal))...)
				continue
			}
			addValue(s.rawVal, queryValue(s.rawVal))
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
		inline := kvHasInlineFlag(pairs)
		for _, p := range pairs {
			if valueSecret(p.key, p.value, inline) {
				addValue(dsn[p.valStart:p.valEnd], p.value)
			} else {
				add(looseSecrets(p.value)...)
			}
		}
	}
	add(looseSecrets(dsn)...)
	return out
}

// passwordPieces returns the parts of a raw URL password that a driver can
// read as other parts of the URL, and so quote in an error. url.Parse ends
// the userinfo at the last "@" before the first "/", "?" or "#". When the
// password holds a raw "@", "/", "?" or "#", url.Parse can read a part of
// it as the host (lib/pq dials it: "lookup part: no such host"), the path,
// or the keys and values of the query (lib/pq copies a key into its
// key/value string: missing "=" after "part"). The password is split in
// three ways:
//
//   - at "@/?#", where the fields of the URL end (a host can hold "&",
//     "=", ";" and "+");
//   - also at "&=;+" and whitespace, where the keys, the values and the
//     words of a query end;
//   - at "?&=+" and whitespace only. url.ParseRequestURI, which
//     mergeConnStringOptions uses, does not cut a fragment, so for it a
//     "#" is a part of the query.
//
// Each part is also split at ":" and ",", which separate a host from its
// port and the hosts of a list. The password is split as it is and after
// each of the two decodings (a "+" is a space in a query).
//
// Each part is returned as it is, after each decoding, and in the forms
// that url.QueryEscape and the path encoding of url.URL.String give it.
// The driver options make chanGroup.Open encode the URL again
// (url.Values.Encode and url.URL.String): a part of the password that
// url.ParseRequestURI reads as a query key then has "%21" for "!" and
// "%40" for "@", and a part that it reads as the path has "%28" for "(".
// The merged DSN then has no userinfo, so its RedactUrl form keeps that
// key or path.
func passwordPieces(raw string) []string {
	fieldSep := func(r rune) bool { return strings.ContainsRune("@/?#", r) }
	wordSep := func(r rune) bool { return strings.ContainsRune("@/?#&=;+", r) || unicode.IsSpace(r) }
	requestWordSep := func(r rune) bool { return strings.ContainsRune("?&=+", r) || unicode.IsSpace(r) }
	queryWordSep := func(r rune) bool { return strings.ContainsRune("#&=+", r) || unicode.IsSpace(r) }
	requestQueryWordSep := func(r rune) bool { return strings.ContainsRune("&=+", r) || unicode.IsSpace(r) }
	queryKeySep := func(r rune) bool { return strings.ContainsRune("#&=", r) }
	requestQueryKeySep := func(r rune) bool { return strings.ContainsRune("&=", r) }
	hostSep := func(r rune) bool { return r == ':' || r == ',' }
	var out []string
	split := func(s string, seps ...func(rune) bool) {
		for _, v := range []string{s, unescapeOrRaw(s), queryValue(s)} {
			for _, sep := range seps {
				for _, p := range strings.FieldsFunc(v, sep) {
					for _, f := range []string{p, unescapeOrRaw(p), queryValue(p)} {
						out = append(out, f, url.QueryEscape(f), (&url.URL{Path: f}).EscapedPath())
					}
					out = append(out, strings.FieldsFunc(p, hostSep)...)
				}
			}
		}
	}
	split(raw, fieldSep, wordSep, requestWordSep)
	// The query of url.Parse starts at the first raw "?". After it, "?",
	// "/" and "@" are bytes of a key or a value, so a key can join the
	// parts around a later "?" (missing "=" after "ab?cd"). The text after
	// the first "?" is split where a query word ends: at "#&=+" and
	// whitespace, and at "&=+" and whitespace for url.ParseRequestURI. It
	// is also split where a query key or value ends ("#&=", and "&=" for
	// url.ParseRequestURI), because url.Values.Encode encodes each key and
	// value as a whole, with "+" for a space.
	if q := strings.IndexByte(raw, '?'); q >= 0 {
		split(raw[q+1:], queryWordSep, requestQueryWordSep, queryKeySep, requestQueryKeySep)
	}
	return out
}

// looseKeyRe matches "key=" (with optional spaces around "=") at the start
// of the input or after a space, ";", "&" or "?", as in a URL query or an
// ADO.NET connection string.
var looseKeyRe = regexp.MustCompile(`(?:^|[\s;&?])([A-Za-z0-9_.-]+)[ \t]*=[ \t]*`)

// libpqKeyRe matches "key=" (with optional spaces around "=") at the start
// of the input or after a space or ";". libpq does not end an unquoted
// value at "?" or "&", so for libpq these are a part of the value.
var libpqKeyRe = regexp.MustCompile(`(?:^|[\s;])([A-Za-z0-9_.-]+)[ \t]*=[ \t]*`)

// looseSecrets finds the values of sensitive keys in a connection string
// that does not tokenize, for example "server=h;user id=u;password=p" or
// a libpq string with an unquoted space in the password. The value of a
// key ends where the next "key=" starts. It finds the keys twice: once as
// looseKeyRe finds them, and once as libpqKeyRe finds them. It returns the
// value and each part of it between spaces, quotes, ";" and "&", because
// an error message can quote one part only. It also returns each part
// between spaces, and each part between spaces and "=": libpq reads the
// word after an unquoted space as a key, up to the next space or "=", and
// its error quotes that word (missing "=" after "b'c\\d"). For the same
// reason it returns the text after each single quote, up to the next space
// or "=": libpq ends a quoted value at the closing quote and reads the text
// right after it as a key.
func looseSecrets(dsn string) []string {
	var out []string
	for _, re := range []*regexp.Regexp{looseKeyRe, libpqKeyRe} {
		locs := re.FindAllStringSubmatchIndex(dsn, -1)
		for i, l := range locs {
			if !isSecretKey(dsn[l[2]:l[3]]) {
				continue
			}
			end := len(dsn)
			if i+1 < len(locs) {
				end = locs[i+1][0]
			}
			out = append(out, valueParts(strings.TrimSpace(dsn[l[1]:end]))...)
		}
	}
	return out
}

// valueParts returns a loose secret value and its parts (see looseSecrets).
func valueParts(val string) []string {
	out := []string{val}
	out = append(out, strings.FieldsFunc(val, func(r rune) bool {
		return r == ';' || r == '&' || r == '\'' || r == '"' || r == ' ' ||
			r == '\t' || r == '\n' || r == '\r' || r == '\v' || r == '\f'
	})...)
	out = append(out, strings.Fields(val)...)
	keyWordSep := func(r rune) bool { return r == '=' || unicode.IsSpace(r) }
	out = append(out, strings.FieldsFunc(val, keyWordSep)...)
	for i, c := range val {
		if c != '\'' {
			continue
		}
		word := val[i+1:]
		if end := strings.IndexFunc(word, keyWordSep); end >= 0 {
			word = word[:end]
		}
		out = append(out, word)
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

// RedactError returns err unchanged if its message does not contain one of
// the connection strings dsns or one of their secrets. Otherwise it returns
// an error with the same chain (errors.Is, errors.As) and a message in
// which each connection string is replaced by its RedactUrl form and each
// secret by "---". It also finds each connection string and each secret in
// the form that %q or %+q gives them.
//
// Give each form of the connection string that a driver can see, for
// example the value as it was read and the value with the driver options
// added. The secrets of all of them are replaced in one pass, the longest
// first.
//
// A *url.Error for one of dsns can also quote parts of the input in its
// inner error (for example `invalid port ":12" after host`). Such an inner
// message is replaced as a whole; one without quotes is kept.
func RedactError(err error, dsns ...string) error {
	return redactError(err, RedactUrl, dsns)
}

// RedactOpenError is RedactError for the error of a driver that opened
// opened, a form of the connection string value (for example value with
// the driver options added). It finds the secrets of both. Each of them is
// replaced as a whole by the RedactUrl form of value, not of opened: the
// driver options encode the URL again, and a password with a raw "?" or
// "/" then becomes a query key or a path, which the RedactUrl form of
// opened keeps.
func RedactOpenError(err error, value, opened string) error {
	redacted := RedactUrl(value)
	return redactError(err, func(string) string { return redacted }, []string{opened, value})
}

// redactError is RedactError, with redact giving the replacement of each
// whole connection string.
func redactError(err error, redact func(string) string, dsns []string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	changed := false
	dsns = uniqueStrings(dsns)

	var uerr *url.Error
	if errors.As(err, &uerr) {
		for _, dsn := range dsns {
			if dsn == "" || !urlErrorIsFor(uerr.URL, dsn) {
				continue
			}
			reason := "invalid connection string"
			if uerr.Err != nil && !strings.Contains(uerr.Err.Error(), `"`) {
				// A reason without a quoted part of the input (for
				// example "missing protocol scheme") is safe to keep.
				reason = uerr.Err.Error()
			}
			msg = uerr.Op + " " + redact(dsn) + ": " + reason
			changed = true
			break
		}
	}
	// The whole DSNs first, the longest first and in each form, so that a
	// secret that is replaced first does not hide the rest of a DSN.
	type dsnForm struct{ form, repl string }
	var whole []dsnForm
	for _, dsn := range dsns {
		if len(dsn) < minSecretLen {
			continue
		}
		redacted := redact(dsn)
		for i, q := range quotedForms(dsn) {
			repl := redacted
			if i > 0 {
				// Keep the message well formed inside its quotes.
				repl = strings.Trim(strconv.QuoteToASCII(redacted), `"`)
			}
			whole = append(whole, dsnForm{q, repl})
		}
	}
	sort.SliceStable(whole, func(i, j int) bool { return len(whole[i].form) > len(whole[j].form) })
	for _, w := range whole {
		if strings.Contains(msg, w.form) {
			msg = strings.ReplaceAll(msg, w.form, w.repl)
			changed = true
		}
	}
	// Then the secrets of all DSNs, the longest first, so that a short
	// secret that is a part of a longer one does not hide the rest of it.
	var forms []string
	for _, dsn := range dsns {
		for _, s := range secretsOf(dsn) {
			if len(s) >= minSecretLen {
				forms = append(forms, quotedForms(s)...)
			}
		}
	}
	sort.SliceStable(forms, func(i, j int) bool { return len(forms[i]) > len(forms[j]) })
	for _, s := range forms {
		if strings.Contains(msg, s) {
			msg = strings.ReplaceAll(msg, s, redactStr)
			changed = true
		}
	}
	if !changed {
		return err
	}
	return &redactedError{msg: msg, err: err}
}

// uniqueStrings returns ss without the repeated values, in the same order.
func uniqueStrings(ss []string) []string {
	var out []string
	seen := make(map[string]bool, len(ss))
	for _, s := range ss {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// urlErrorIsFor reports whether a *url.Error with the URL u is for the
// connection string dsn. u is dsn, or dsn without its surrounding spaces,
// or the start of dsn up to a "#", "?" or "/". url.Parse cuts the
// fragment before it parses the rest, so its error for a password with a
// raw "#" has only the text before the "#".
func urlErrorIsFor(u, dsn string) bool {
	if u == "" {
		return false
	}
	for _, d := range []string{dsn, strings.TrimSpace(dsn)} {
		if u == d {
			return true
		}
		if strings.HasPrefix(d, u) && strings.IndexByte("#?/", d[len(u)]) >= 0 {
			return true
		}
	}
	return false
}

// quotedForms returns s and the forms that s takes inside a message that
// quotes it with %q or %+q (strconv.Quote and strconv.QuoteToASCII,
// without the outer quotes). These differ from s when s holds a
// backslash, a double quote, a control character or, for %+q, a
// non-ASCII character. A form that is the same as s is not repeated.
func quotedForms(s string) []string {
	out := []string{s}
	for _, q := range []string{strconv.Quote(s), strconv.QuoteToASCII(s)} {
		q = q[1 : len(q)-1]
		dup := false
		for _, o := range out {
			if o == q {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, q)
		}
	}
	return out
}
