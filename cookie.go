package main

import (
	"cmp"
	"crypto/sha1"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

var youtubeCookieNames = map[string]struct{}{
	"SID": {}, "HSID": {}, "SSID": {}, "APISID": {}, "SAPISID": {},
	"SAPISID1P": {}, "SAPISID3P": {}, "LOGIN_INFO": {},
	"__Secure-1PSID": {}, "__Secure-3PSID": {},
	"__Secure-1PAPISID": {}, "__Secure-3PAPISID": {},
	"__Secure-1PSIDTS": {}, "__Secure-3PSIDTS": {},
	"__Secure-1PSIDRTS": {}, "__Secure-3PSIDRTS": {},
	"__Secure-1PSIDCC": {}, "__Secure-3PSIDCC": {}, "SIDCC": {},
}

type cookieSet struct {
	order  []string
	values map[string]string
}

func newCookieSet() cookieSet { return cookieSet{values: make(map[string]string)} }

func (s *cookieSet) set(name, value string) {
	if _, ok := s.values[name]; !ok {
		s.order = append(s.order, name)
	}
	s.values[name] = value
}

func (s *cookieSet) delete(name string) {
	if _, ok := s.values[name]; !ok {
		return
	}
	delete(s.values, name)
	for i, entry := range s.order {
		if entry == name {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
}

func (s cookieSet) header() string {
	pairs := make([]string, 0, len(s.order))
	for _, name := range s.order {
		if value, ok := s.values[name]; ok {
			pairs = append(pairs, (&http.Cookie{Name: name, Value: value}).String())
		}
	}
	return strings.Join(pairs, "; ")
}

func allowedCookieName(name string) bool {
	_, ok := youtubeCookieNames[name]
	return ok
}

func parseCookieHeader(raw string) (cookieSet, error) {
	set := newCookieSet()
	cookies, err := http.ParseCookie(raw)
	if err != nil {
		return cookieSet{}, err
	}
	for _, cookie := range cookies {
		if !allowedCookieName(cookie.Name) {
			continue
		}
		if cookie.Valid() != nil {
			return cookieSet{}, fmt.Errorf("invalid cookie")
		}
		set.set(cookie.Name, cookie.Value)
	}
	return set, nil
}

func cleanCookie(raw string) string {
	raw = strings.TrimSpace(strings.Trim(strings.TrimSpace(raw), "`"))
	if raw == "" {
		return ""
	}
	if strings.Contains(raw, "\n") || strings.Contains(raw, "\r") || strings.Count(raw, "\t") >= 6 {
		return netscapeCookie(raw, time.Now().Unix())
	}
	if prefix, value, ok := strings.Cut(raw, ":"); ok && strings.EqualFold(prefix, "Cookie") {
		raw = strings.TrimSpace(value)
	}
	raw = strings.TrimSuffix(raw, ";")
	set, err := parseCookieHeader(raw)
	if err != nil {
		return ""
	}
	return set.header()
}

func netscapeCookie(raw string, now int64) string {
	set := newCookieSet()
	for line := range strings.Lines(raw) {
		last := !strings.HasSuffix(line, "\n")
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if strings.HasPrefix(strings.ToLower(line), "#httponly_") {
			line = line[len("#HttpOnly_"):]
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, "\t")
		if last && len(fields) == 6 {
			continue
		}
		if len(fields) != 7 {
			return ""
		}
		domain := strings.ToLower(strings.TrimPrefix(fields[0], "."))
		if domain != "music.youtube.com" && domain != "youtube.com" {
			continue
		}
		if domain == "youtube.com" && !strings.EqualFold(fields[1], "TRUE") {
			continue
		}
		if fields[2] == "" || !cookiePathMatches("/youtubei/v1/player", fields[2]) {
			continue
		}
		expires, err := strconv.ParseInt(fields[4], 10, 64)
		if err != nil || expires != 0 && expires <= now {
			continue
		}
		if !allowedCookieName(fields[5]) {
			continue
		}
		cookie := &http.Cookie{Name: fields[5], Value: fields[6]}
		if cookie.Valid() != nil {
			return ""
		}
		set.set(cookie.Name, cookie.Value)
	}
	return set.header()
}

func cookieAuthorization(raw string, now time.Time) string {
	cookies, err := http.ParseCookie(raw)
	if err != nil {
		return ""
	}
	var sid, first, third string
	for _, cookie := range cookies {
		switch cookie.Name {
		case "SAPISID":
			sid = cookie.Value
		case "SAPISID3P", "__Secure-3PAPISID":
			third = cookie.Value
		case "SAPISID1P", "__Secure-1PAPISID":
			first = cookie.Value
		}
	}
	timestamp := strconv.FormatInt(now.Unix(), 10)
	var headers []string
	for _, entry := range []struct{ scheme, sid string }{
		{"SAPISIDHASH", cmp.Or(sid, third)},
		{"SAPISID1PHASH", first},
		{"SAPISID3PHASH", third},
	} {
		if entry.sid == "" {
			continue
		}
		digest := sha1.Sum([]byte(timestamp + " " + entry.sid + " " + origin))
		headers = append(headers, fmt.Sprintf("%s %s_%x", entry.scheme, timestamp, digest))
	}
	return strings.Join(headers, " ")
}

func validCookieHeader(raw string) bool {
	if raw == "" || strings.ContainsAny(raw, "\r\n") {
		return false
	}
	_, err := parseCookieHeader(raw)
	return err == nil
}

func cookieDomainMatches(domain string) bool {
	domain = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(domain), "."))
	return domain == "" || domain == "music.youtube.com" || domain == "youtube.com"
}

func defaultCookiePath(requestPath string) string {
	if requestPath == "" || requestPath[0] != '/' {
		return "/"
	}
	if i := strings.LastIndexByte(requestPath, '/'); i > 0 {
		return requestPath[:i]
	}
	return "/"
}

func cookiePathMatches(requestPath, cookiePath string) bool {
	if cookiePath == "" {
		cookiePath = "/"
	}
	if cookiePath == "/" || requestPath == cookiePath {
		return true
	}
	return (strings.HasPrefix(requestPath, cookiePath) && strings.HasSuffix(cookiePath, "/")) ||
		(strings.HasPrefix(requestPath, cookiePath) && len(requestPath) > len(cookiePath) && requestPath[len(cookiePath)] == '/')
}

func mergeSetCookies(base string, response *http.Response, requestPath string) (string, bool) {
	set, err := parseCookieHeader(base)
	if err != nil {
		set = newCookieSet()
	}
	changed := false
	for _, cookie := range response.Cookies() {
		if !allowedCookieName(cookie.Name) || !cookieDomainMatches(cookie.Domain) {
			continue
		}
		path := cookie.Path
		if path == "" {
			path = defaultCookiePath(requestPath)
		}
		if !cookiePathMatches(requestPath, path) {
			continue
		}
		remove := cookie.MaxAge < 0 || !cookie.Expires.IsZero() && cookie.Expires.Before(time.Now())
		if remove {
			if _, ok := set.values[cookie.Name]; ok {
				set.delete(cookie.Name)
				changed = true
			}
			continue
		}
		if cookie.Valid() != nil {
			continue
		}
		if set.values[cookie.Name] != cookie.Value {
			set.set(cookie.Name, cookie.Value)
			changed = true
		}
	}
	return set.header(), changed
}
