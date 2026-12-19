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

func cleanCookie(raw string) string {
	raw = strings.TrimSpace(strings.Trim(strings.TrimSpace(raw), "`"))
	if strings.Count(raw, "\t") >= 6 {
		return netscapeCookie(raw, time.Now().Unix())
	}
	if prefix, value, ok := strings.Cut(raw, ":"); ok && strings.EqualFold(prefix, "Cookie") {
		raw = strings.TrimSpace(value)
	}
	return strings.TrimSuffix(raw, ";")
}

func netscapeCookie(raw string, now int64) string {
	var pairs []string
	for line := range strings.Lines(raw) {
		last := !strings.HasSuffix(line, "\n")
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		line = strings.TrimPrefix(line, "#HttpOnly_")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, "\t")
		// Telegram会裁掉最后一行空值前的制表符。
		if last && len(fields) == 6 {
			continue
		}
		if len(fields) != 7 {
			return ""
		}
		domain := strings.ToLower(strings.TrimPrefix(fields[0], "."))
		if domain != "music.youtube.com" && !(domain == "youtube.com" && fields[1] == "TRUE") {
			continue
		}
		if !strings.HasPrefix("/youtubei/v1/", strings.TrimSuffix(fields[2], "/")+"/") || fields[2] == "" {
			continue
		}
		expires, err := strconv.ParseInt(fields[4], 10, 64)
		if err != nil || expires != 0 && expires <= now {
			continue
		}
		cookie := http.Cookie{Name: fields[5], Value: fields[6]}
		if cookie.Valid() != nil {
			return ""
		}
		pairs = append(pairs, cookie.String())
	}
	return strings.Join(pairs, "; ")
}

// 按YouTube网页会话协议，为当前请求生成绑定时间和Origin的认证头。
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
		case "__Secure-1PAPISID":
			first = cookie.Value
		case "__Secure-3PAPISID":
			third = cookie.Value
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
	_, err := http.ParseCookie(raw)
	return err == nil
}
