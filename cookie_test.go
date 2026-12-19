package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk/plugintest"
)

func TestCleanCookieFiltersSessionFields(t *testing.T) {
	for _, tc := range []struct {
		name, input, want string
	}{
		{"single line", "SID=sid; PREF=volume=100; _ga=ignored; SAPISID=api", "SID=sid; SAPISID=api"},
		{"prefix and trailing semicolon", " Cookie: SID=sid; YSC=ignored; LOGIN_INFO=login; ", "SID=sid; LOGIN_INFO=login"},
		{"netscape", "# Netscape HTTP Cookie File\n#HttpOnly_.youtube.com\tTRUE\t/\tTRUE\t0\tLOGIN_INFO\tlogin\n.music.youtube.com\tTRUE\t/\tTRUE\t0\tPREF\tignored\n.youtube.com\tTRUE\t/\tTRUE\t0\t__Secure-1PSIDTS\tts\nyoutube.com\tFALSE\t/\tTRUE\t0\tSID\twrong-scope\n", "LOGIN_INFO=login; __Secure-1PSIDTS=ts"},
		{"empty", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := cleanCookie(tc.input); got != tc.want {
				t.Fatalf("cleanCookie() = %q, want %q", got, tc.want)
			}
			if got := cleanCookie(tc.input); !validCookieHeader(got) && got != "" {
				t.Fatal("filtered cookie is not a valid header")
			}
		})
	}
	if validCookieHeader("SID=ok\r\nInjected: yes") {
		t.Fatal("newline injection accepted")
	}
}

func TestMergeSetCookiesHonorsScopeAndDeletion(t *testing.T) {
	expired := time.Now().Add(-time.Hour).UTC().Format(http.TimeFormat)
	response := &http.Response{Header: http.Header{
		"Set-Cookie": {
			"SID=new; Path=/youtubei/v1; Domain=.youtube.com; Secure",
			"SID=latest; Path=/youtubei/v1; Domain=.youtube.com; Secure",
			"PREF=ignored; Path=/youtubei/v1",
			"HSID=wrong-path; Path=/watch",
			"SSID=expired; Expires=" + expired + "; Path=/youtubei/v1",
			"APISID=other-domain; Domain=example.org",
		},
	}}
	got, changed := mergeSetCookies("SID=old; HSID=old", response, "/youtubei/v1/player")
	if !changed || got != "SID=latest; HSID=old" {
		t.Fatalf("merged cookies = %q, changed=%v", got, changed)
	}
	deleted := &http.Response{Header: http.Header{
		"Set-Cookie": {"SID=; Max-Age=-1; Path=/youtubei/v1; Domain=.youtube.com"},
	}}
	got, changed = mergeSetCookies(got, deleted, "/youtubei/v1/search")
	if !changed || got != "HSID=old" {
		t.Fatalf("deleted cookies = %q, changed=%v", got, changed)
	}
}

func TestCookieRenewalPersistsFilteredHeaders(t *testing.T) {
	h := plugintest.New(t)
	call(t, h, "init", map[string]string{"credential": "SID=old"}, nil)
	h.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("Cookie") != "SID=old" {
			t.Fatalf("unexpected initial cookie")
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Set-Cookie": {
					"SID=new; Path=/youtubei/v1; Domain=.youtube.com",
					"__Secure-1PSIDTS=rotated; Path=/youtubei/v1; Domain=.youtube.com",
					"PREF=ignored; Path=/youtubei/v1",
				},
			},
			Body: io.NopCloser(strings.NewReader(`{"responseContext":{}}`)),
		}, nil
	})
	call(t, h, "provider.search", map[string]any{"keyword": "Song", "limit": 1}, nil)
	if got := string(h.KV["cookie"]); got != "SID=new; __Secure-1PSIDTS=rotated" {
		t.Fatalf("saved cookie = %q", got)
	}
	if _, ok := h.KV["expired"]; ok {
		t.Fatal("successful renewal left expired marker")
	}
	call(t, h, "init", nil, nil)
}
