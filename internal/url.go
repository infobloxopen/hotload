package internal

import (
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// UnparsableDSN replaces a connection string that RedactUrl cannot
// classify. It holds no text of the input.
const UnparsableDSN = "<unparsable dsn redacted>"

// redactStr replaces the middle of a user name, and a secret when no
// random token is available.
const redactStr = "---"

var (
	rss SecretSink

	// schemeRe matches a URL scheme (RFC 3986, section 3.1).
	schemeRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*$`)
	// queryKeyRe matches the name of a query parameter. A key of another
	// shape can be the tail of a password with a raw "&".
	queryKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_. -]*$`)

	// kvKeywords are the keys that a key/value connection string can
	// hold: the connection parameters of libpq, and "username". A string
	// with any other key is not classified, because a password with a raw
	// "=" or white space reads as pairs with such keys.
	kvKeywords = map[string]bool{
		"host": true, "hostaddr": true, "port": true, "dbname": true,
		"user": true, "username": true, "password": true, "passfile": true,
		"require_auth": true, "channel_binding": true, "connect_timeout": true,
		"client_encoding": true, "options": true, "application_name": true,
		"fallback_application_name": true, "keepalives": true,
		"keepalives_idle": true, "keepalives_interval": true,
		"keepalives_count": true, "tcp_user_timeout": true, "replication": true,
		"gssencmode": true, "sslmode": true, "requiressl": true,
		"sslnegotiation": true, "sslcompression": true, "sslcert": true,
		"sslkey": true, "sslkeylogfile": true, "sslpassword": true,
		"sslcertmode": true, "sslrootcert": true, "sslcrl": true,
		"sslcrldir": true, "sslsni": true, "requirepeer": true,
		"ssl_min_protocol_version": true, "ssl_max_protocol_version": true,
		"min_protocol_version": true, "max_protocol_version": true,
		"krbsrvname": true, "gsslib": true, "gssdelegation": true,
		"service": true, "target_session_attrs": true,
		"load_balance_hosts": true, "scram_client_key": true,
		"scram_server_key": true, "oauth_issuer": true, "oauth_client_id": true,
		"oauth_client_secret": true, "oauth_scope": true,
	}
)

func init() {
	rss = NewRandomSecretSink(20)
}

// RedactUrl returns a form of a connection string that is safe to log.
//
// It accepts two forms:
//
//   - A URL ("scheme://user:password@host/path?query"). The user name keeps
//     its first and last character, the password becomes a random token
//     (the same password gives the same token), and the values of secret
//     query parameters (see querySecret) become random tokens. The fragment
//     is dropped. A URL with an "@" after its first "/", "?" or "#" is
//     ambiguous (see redactURLForm) and gives the placeholder.
//   - A key/value string ("host=h user=u password=p dbname=d"), with values
//     optionally in single quotes and with backslash escapes. The user is
//     redacted as in the URL form and secret values become random tokens.
//     The other pairs stay as they are. Each key must be a keyword in
//     kvKeywords (the match ignores case).
//
// RedactUrl fails closed: for any other input, and for input of one of
// these forms that it cannot parse, it returns a fixed placeholder that
// holds no text of the input after the URL scheme. This includes a single
// word, because a connection string that holds only a password has this
// shape.
func RedactUrl(dsn string) string {
	if dsn == "" {
		return ""
	}
	if scheme, rest, ok := strings.Cut(dsn, "://"); ok && schemeRe.MatchString(scheme) {
		return redactURLForm(scheme, rest)
	}
	if strings.Contains(dsn, "=") {
		return redactKeyValueForm(dsn)
	}
	return UnparsableDSN
}

// redactURLForm redacts "scheme://" + rest.
func redactURLForm(scheme, rest string) string {
	unparsable := scheme + "://" + UnparsableDSN

	// The user information runs to the last "@", so a raw "@" or ":" in a
	// password is redacted. If an "@" comes after the first "/", "?" or
	// "#", the input has two readings: a password with a raw "/", "?" or
	// "#", or an "@" in the path, query or fragment (for example
	// "postgres://h/db?password=a@b"). Each reading puts a part of a
	// possible secret in the other's host, so the input is unparsable.
	var userinfo, hostpart string
	at := strings.LastIndex(rest, "@")
	if delim := strings.IndexAny(rest, "/?#"); at >= 0 && delim >= 0 && at > delim {
		return unparsable
	}
	if at >= 0 {
		userinfo, hostpart = rest[:at], rest[at+1:]
	} else {
		hostpart = rest
	}

	// url.Parse accepts raw white space in the path and the query. A URL
	// with white space there can hold key/value text, such as
	// "/appdb password=secret", so it is unparsable.
	if strings.ContainsFunc(hostpart, unicode.IsSpace) {
		return unparsable
	}
	u, err := url.Parse(scheme + "://" + hostpart)
	if err != nil || u.Opaque != "" || u.User != nil || !queryDecodes(u.RawQuery) {
		return unparsable
	}

	user, password, _ := strings.Cut(userinfo, ":")
	u.User = url.UserPassword(redactUser(unescapeOrRaw(user)), redactSecret(unescapeOrRaw(password)))
	u.RawQuery = redactQuery(u.RawQuery, hasInlineFlag(u.RawQuery))
	u.Fragment, u.RawFragment = "", ""
	return u.String()
}

// queryDecodes reports whether each key and each value of a raw query
// decodes, and whether each key is a parameter name (not empty). Pairs
// are separated by "&" or ";". A bad escape, or a key of another shape,
// can be part of a password with a raw "&" or "=", so the query cannot be
// split safely.
func queryDecodes(rawQuery string) bool {
	for _, part := range strings.FieldsFunc(rawQuery, func(r rune) bool { return r == '&' || r == ';' }) {
		key, value, _ := strings.Cut(part, "=")
		k, err := url.QueryUnescape(key)
		if err != nil || !queryKeyRe.MatchString(k) {
			return false
		}
		if _, err := url.QueryUnescape(value); err != nil {
			return false
		}
	}
	return true
}

// hasInlineFlag reports whether a raw query has an "sslinline" parameter,
// with any value. With this parameter, some drivers read sslcert, sslkey
// and sslrootcert as PEM text, not as file paths. The key is decoded and
// matched as in isSecretKey.
func hasInlineFlag(rawQuery string) bool {
	for _, part := range strings.FieldsFunc(rawQuery, func(r rune) bool { return r == '&' || r == ';' }) {
		key, _, _ := strings.Cut(part, "=")
		if k, err := url.QueryUnescape(key); err != nil || normalizeKey(k) == "sslinline" {
			return true
		}
	}
	return false
}

// redactQuery redacts the values of secret parameters in a raw query.
// It edits the query in place, so the order and the encoding of the other
// parameters do not change. inline tells if the query has the
// "sslinline" parameter (see hasInlineFlag).
func redactQuery(rawQuery string, inline bool) string {
	if rawQuery == "" {
		return rawQuery
	}
	parts := strings.Split(rawQuery, "&")
	for i, part := range parts {
		key, value, ok := strings.Cut(part, "=")
		if !ok {
			// Not a key=value pair. It can be the tail of a password
			// that holds a raw "&".
			if part != "" {
				parts[i] = redactStr
			}
			continue
		}
		if querySecret(part, inline) {
			parts[i] = key + "=" + redactSecret(value)
		}
	}
	return strings.Join(parts, "&")
}

// querySecret reports whether a query pair can hold a secret. A pair can
// also hold more pairs separated by ";". A key or a value that does not
// decode counts as secret. See valueSecret for the other rules.
func querySecret(part string, inline bool) bool {
	for _, sub := range strings.Split(part, ";") {
		key, value, _ := strings.Cut(sub, "=")
		k, err := url.QueryUnescape(key)
		if err != nil {
			return true
		}
		v, err := url.QueryUnescape(value)
		if err != nil || valueSecret(k, v, inline) {
			return true
		}
	}
	return false
}

// valueSecret reports whether the value of a parameter can be a secret:
// the key is secret (see isSecretKey), the value holds PEM text, or the
// key names a certificate and inline is true (the value is then PEM text,
// see hasInlineFlag).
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

// normalizeKey makes a parameter name lower case and removes "_" and "-".
func normalizeKey(key string) string {
	return strings.NewReplacer("_", "", "-", "").Replace(strings.ToLower(key))
}

// isSecretKey reports whether the value of a parameter named key can be a
// secret. The match ignores case, "_" and "-". The client key parameter
// "sslkey" is secret: it can name a file or, with "sslinline", hold the
// private key.
func isSecretKey(key string) bool {
	k := normalizeKey(key)
	switch k {
	case "pass", "passwd", "pwd", "pw", "key", "sig", "auth", "sslkey":
		return true
	}
	for _, s := range []string{
		"password", "passphrase", "secret", "token", "credential",
		"apikey", "accesskey", "privatekey", "clientkey", "serverkey",
		"signature",
	} {
		if strings.Contains(k, s) {
			return true
		}
	}
	return false
}

// redactKeyValueForm redacts a key/value connection string in the format
// of libpq: pairs separated by white space, "key = value", values in
// single quotes when they hold white space, and backslash escapes. Input
// that does not follow this format gives the placeholder.
func redactKeyValueForm(dsn string) string {
	var out []string
	i, n := 0, len(dsn)
	skipSpace := func() {
		for i < n && isSpace(dsn[i]) {
			i++
		}
	}
	for {
		skipSpace()
		if i >= n {
			break
		}

		start := i
		for i < n && dsn[i] != '=' && !isSpace(dsn[i]) {
			i++
		}
		key := dsn[start:i]
		skipSpace()
		if i >= n || dsn[i] != '=' || !kvKeywords[strings.ToLower(key)] {
			return UnparsableDSN
		}
		i++
		skipSpace()

		var value strings.Builder
		valueStart := i
		if i < n && dsn[i] == '\'' {
			i++
			closed := false
			for i < n {
				c := dsn[i]
				i++
				switch c {
				case '\\':
					if i >= n {
						return UnparsableDSN
					}
					value.WriteByte(dsn[i])
					i++
				case '\'':
					closed = true
				default:
					value.WriteByte(c)
				}
				if closed {
					break
				}
			}
			if !closed || (i < n && !isSpace(dsn[i])) {
				return UnparsableDSN
			}
		} else {
			for i < n && !isSpace(dsn[i]) {
				c := dsn[i]
				i++
				switch c {
				case '\\':
					if i >= n {
						return UnparsableDSN
					}
					value.WriteByte(dsn[i])
					i++
				case '=', ';', '\'':
					// Not libpq format (for example "a=b;c=d"): the
					// pairs cannot be told apart.
					return UnparsableDSN
				default:
					value.WriteByte(c)
				}
			}
		}
		raw := dsn[valueStart:i]

		switch k := strings.ToLower(key); {
		case k == "user" || k == "username":
			raw = redactUser(value.String())
		case valueSecret(k, value.String(), false):
			raw = redactSecret(value.String())
		}
		out = append(out, key+"="+raw)
	}
	if len(out) == 0 {
		return UnparsableDSN
	}
	return strings.Join(out, " ")
}

// isSpace matches the white space of libpq (C isspace).
func isSpace(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\r', '\f', '\v':
		return true
	}
	return false
}

// redactUser keeps the first and the last character of a user name.
func redactUser(username string) string {
	if username == "" {
		username = "user"
	}
	first, _ := utf8.DecodeRuneInString(username)
	last, _ := utf8.DecodeLastRuneInString(username)
	return string(first) + redactStr + string(last)
}

// redactSecret returns the random token for a secret. An empty secret
// gets the token of the word "password", as before.
func redactSecret(secret string) string {
	if secret == "" {
		secret = "password"
	}
	token, err := rss.Add(secret)
	if err != nil {
		return redactStr
	}
	return token
}

func unescapeOrRaw(s string) string {
	if u, err := url.PathUnescape(s); err == nil {
		return u
	}
	return s
}
