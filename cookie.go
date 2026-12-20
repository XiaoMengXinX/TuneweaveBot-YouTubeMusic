package main

import (
	"cmp"
	"crypto/sha1"
	"fmt"
	"net/http"
	"slices"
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

// 所有音乐站API共用一行Cookie，只能保留覆盖整个目录的条目。
const musicAPIPath = "/youtubei/v1/"

type cookiePair struct {
	Name, Value, Domain, Path string
	Expires                   int64
}

type cookieSet []cookiePair

func (s cookieSet) index(key cookiePair) int {
	return slices.IndexFunc(s, func(c cookiePair) bool {
		// 单行请求头没有作用域信息，收到首次轮换时按名称替换。
		return c.Name == key.Name && (c.Domain == "" || c.Domain == key.Domain && c.Path == key.Path)
	})
}

func (s *cookieSet) set(c cookiePair) {
	if i := s.index(c); i >= 0 {
		(*s)[i] = c
	} else {
		*s = append(*s, c)
	}
}

func (s cookieSet) forPath(path string) cookieSet {
	var selected cookieSet
	for _, c := range s {
		if !strings.HasPrefix(path, c.Path) {
			continue
		}
		i := slices.IndexFunc(selected, func(old cookiePair) bool { return old.Name == c.Name })
		if i < 0 {
			selected = append(selected, c)
		} else if old := selected[i]; len(c.Path) > len(old.Path) || len(c.Path) == len(old.Path) && len(c.Domain) > len(old.Domain) {
			selected[i] = c
		}
	}
	return selected
}

func (s cookieSet) header() string {
	pairs := make([]string, len(s))
	for i, c := range s {
		pairs[i] = (&http.Cookie{Name: c.Name, Value: c.Value}).String()
	}
	return strings.Join(pairs, "; ")
}

// 单行格式无法保存作用域和有效期，需要时沿用Netscape格式。
func (s cookieSet) credential() string {
	if !slices.ContainsFunc(s, func(c cookiePair) bool { return c.Domain != "" }) {
		return s.header()
	}
	var b strings.Builder
	for _, c := range s {
		domain := "music.youtube.com\tFALSE"
		// 单行输入的其余字段采用YouTube账号Cookie的父域，便于后续按域轮换。
		if c.Domain != "music.youtube.com" {
			domain = ".youtube.com\tTRUE"
		}
		fmt.Fprintf(&b, "%s\t%s\tTRUE\t%d\t%s\t%s\n", domain, c.Path, c.Expires, c.Name, c.Value)
	}
	return b.String()
}

func allowedCookieName(name string) bool {
	_, ok := youtubeCookieNames[name]
	return ok
}

func parseCookies(raw string) cookieSet {
	raw = strings.Trim(raw, " \r\n`")
	if strings.ContainsAny(raw, "\r\n") || strings.Count(raw, "\t") >= 6 {
		return netscapeCookies(raw, time.Now().Unix())
	}
	if prefix, value, ok := strings.Cut(raw, ":"); ok && strings.EqualFold(prefix, "Cookie") {
		raw = strings.TrimSpace(value)
	}
	cookies, err := http.ParseCookie(strings.TrimSuffix(raw, ";"))
	if err != nil {
		return nil
	}
	var set cookieSet
	for _, cookie := range cookies {
		if allowedCookieName(cookie.Name) && cookie.Value != "" {
			set.set(cookiePair{Name: cookie.Name, Value: cookie.Value, Path: "/"})
		}
	}
	return set
}

func netscapeCookies(raw string, now int64) cookieSet {
	var set cookieSet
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
		// 提交入口会裁掉末行空值前的Tab。
		if last && len(fields) == 6 {
			continue
		}
		if len(fields) != 7 {
			return nil
		}
		domain := strings.ToLower(strings.TrimPrefix(fields[0], "."))
		if !musicCookieDomain(domain) || !musicCookiePath(fields[2]) {
			continue
		}
		if domain == "youtube.com" && !strings.EqualFold(fields[1], "TRUE") {
			continue
		}
		if fields[6] == "" || !allowedCookieName(fields[5]) {
			continue
		}
		expires, err := strconv.ParseInt(fields[4], 10, 64)
		if err != nil || expires != 0 && expires <= now {
			continue
		}
		cookie := &http.Cookie{Name: fields[5], Value: fields[6]}
		if cookie.Valid() != nil {
			return nil
		}
		set.set(cookiePair{cookie.Name, cookie.Value, domain, fields[2], expires})
	}
	return set
}

func (cookies cookieSet) authorization(now time.Time) string {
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

func musicCookieDomain(domain string) bool {
	return domain == "music.youtube.com" || domain == "youtube.com"
}

func musicCookiePath(path string) bool {
	return path != "" && strings.HasPrefix(musicAPIPath, strings.TrimSuffix(path, "/")+"/")
}

func validRotation(c *http.Cookie) bool {
	if !allowedCookieName(c.Name) || c.Valid() != nil {
		return false
	}
	if c.Domain != "" && !musicCookieDomain(strings.ToLower(strings.TrimPrefix(c.Domain, "."))) {
		return false
	}
	// net/http会将格式错误的属性留在Unparsed，不能当成省略作用域。
	for _, attr := range c.Unparsed {
		key, _, _ := strings.Cut(attr, "=")
		if strings.EqualFold(strings.TrimSpace(key), "path") || strings.EqualFold(strings.TrimSpace(key), "domain") {
			return false
		}
	}
	return c.Path == "" || musicCookiePath(c.Path)
}

func (s cookieSet) merge(cookies []*http.Cookie, now time.Time) cookieSet {
	if len(cookies) == 0 {
		return s
	}
	updated := slices.Clone(s)
	for _, cookie := range cookies {
		if !validRotation(cookie) {
			continue
		}
		pair := cookiePair{Name: cookie.Name, Value: cookie.Value, Domain: cmp.Or(strings.ToLower(strings.TrimPrefix(cookie.Domain, ".")), "music.youtube.com"), Path: cmp.Or(cookie.Path, "/youtubei/v1")}
		if cookie.MaxAge < 0 || cookie.MaxAge == 0 && !cookie.Expires.IsZero() && !cookie.Expires.After(now) {
			if i := updated.index(pair); i >= 0 {
				updated = slices.Delete(updated, i, i+1)
			}
		} else if cookie.Value != "" {

			if cookie.MaxAge > 0 {
				pair.Expires = now.Unix() + int64(cookie.MaxAge)
			} else if !cookie.Expires.IsZero() {
				pair.Expires = cookie.Expires.Unix()
			}
			updated.set(pair)
		}
	}
	return updated
}
