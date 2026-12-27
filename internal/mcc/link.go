package mcc

import (
	"regexp"
	"strings"
)

var (
	// A link anywhere in the text: «Поделиться» puts a title in front of it.
	linkPattern  = regexp.MustCompile(`(?i)https?://([^\s/?#]+)`)
	startPattern = regexp.MustCompile(`^[a-zа-яё0-9][a-zа-яё0-9.-]+$`)
	hostPattern  = regexp.MustCompile(`^[a-zа-яё0-9-]+(\.[a-zа-яё0-9-]+)*\.[a-zа-яё][a-zа-яё0-9-]+$`)
)

// LinkHost finds the host of the site a query points to, without www; empty
// when it names none.
func LinkHost(query string) string {
	host := hostIn(query)
	if !hostPattern.MatchString(host) {
		return ""
	}
	return host
}

// siteStart is what an address half typed into the query starts with; empty
// when the query is no address.
func siteStart(query string) string {
	host := hostIn(query)
	if !startPattern.MatchString(host) {
		return ""
	}
	return host
}

func hostIn(query string) string {
	host, _, _ := strings.Cut(strings.TrimSpace(query), "/")
	if m := linkPattern.FindStringSubmatch(query); m != nil {
		host = m[1]
	}
	host = strings.ToLower(host)
	host, _, _ = strings.Cut(host, ":")
	return strings.TrimPrefix(host, "www.")
}
