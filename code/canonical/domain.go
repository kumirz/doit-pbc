package canonical

import (
	"net/url"
	"strings"
)

// Free-mail domains identify a mailbox provider, not an Organization, so
// they never become a matching key.
var freeMail = map[string]bool{
	"gmail.com": true, "googlemail.com": true, "yahoo.com": true, "outlook.com": true,
	"hotmail.com": true, "live.com": true, "icloud.com": true, "proton.me": true, "protonmail.com": true,
}

// NormalizeDomain turns a website or domain into the lowercase host used as
// the Organization matching key: scheme, "www.", path and port are removed.
// It returns false for empty input and for free-mail domains.
func NormalizeDomain(raw string) (string, bool) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return "", false
	}
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" {
		return "", false
	}
	host := strings.TrimPrefix(u.Hostname(), "www.")
	if !strings.Contains(host, ".") || freeMail[host] {
		return "", false
	}
	return host, true
}
