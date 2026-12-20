package main

import (
	"bytes"
	"crypto/sha256"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk"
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
		{"empty session", "SID=; PREF=ignored", ""},
		{"injection", "SID=ok\r\nInjected: yes", ""},
		{"invalid value", "SID=bad\x01", ""},
		{"expired", ".youtube.com\tTRUE\t/\tTRUE\t1\tSID\texpired", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseCookies(tc.input).header(); got != tc.want {
				t.Fatal("unexpected filtered cookie")
			}
		})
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
	got := parseCookies("SID=old; HSID=old").merge(response.Cookies(), time.Now())
	if got.header() != "SID=latest; HSID=old" {
		t.Fatal("unexpected merged cookies")
	}
	deleted := &http.Response{Header: http.Header{
		"Set-Cookie": {"SID=; Max-Age=-1; Path=/youtubei/v1; Domain=.youtube.com"},
	}}
	got = got.merge(deleted.Cookies(), time.Now())
	if got.header() != "HSID=old" {
		t.Fatal("unexpected remaining cookies")
	}
}

func TestCookieRenewalPersistsFilteredHeaders(t *testing.T) {
	h := plugintest.New(t)
	call(t, h, "init", map[string]string{"credential": "SID=old"}, nil)
	h.KV["expired"] = []byte("stale")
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
	if got := parseCookies(string(h.KV["cookie"])).header(); got != "SID=new; __Secure-1PSIDTS=rotated" {
		t.Fatal("unexpected stored session")
	}
	if _, ok := h.KV["expired"]; ok {
		t.Fatal("successful renewal left expired marker")
	}
	call(t, h, "init", nil, nil)
}

func TestCookieSharedAPIPath(t *testing.T) {
	for _, tc := range []struct {
		path string
		want bool
	}{
		{"/", true}, {"/youtubei", true}, {"/youtubei/", true},
		{"/youtubei/v1", true}, {"/youtubei/v1/", true},
		{"/youtubei/v", false}, {"/youtubei/v10", false}, {"youtubei", false},
		{"/youtubei/v1/player", false}, {"/youtubei/v1/search", false},
	} {
		t.Run(tc.path, func(t *testing.T) {
			raw := "music.youtube.com\tFALSE\t" + tc.path + "\tTRUE\t0\tSID\tfixture"
			if (len(parseCookies(raw)) != 0) != tc.want {
				t.Fatal("unexpected Netscape scope")
			}
			rotation, err := http.ParseSetCookie("SID=fixture; Path=" + tc.path)
			if err != nil {
				t.Fatal(err)
			}
			if (len(cookieSet(nil).merge([]*http.Cookie{rotation}, time.Now())) != 0) != tc.want {
				t.Fatal("unexpected rotation scope")
			}
		})
	}
}

func TestCookieExpiration(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	past := now.Add(-time.Hour).Format(http.TimeFormat)
	future := now.Add(time.Hour).Format(http.TimeFormat)
	for _, tc := range []struct{ name, attributes, want string }{
		{"positive max age", "Max-Age=60; Expires=" + past, "SID=new"},
		{"zero max age", "Expires=" + future + "; Max-Age=0", ""},
		{"negative max age", "Max-Age=-5; Expires=" + future, ""},
		{"expired", "Expires=" + past, ""},
		{"expires now", "Expires=" + now.Format(http.TimeFormat), ""},
		{"future", "Expires=" + future, "SID=new"},
		{"invalid deletion", "Max-Age=0; Partitioned", "SID=old"},
		{"invalid path", "Max-Age=0; Path=\"/watch\"", "SID=old"},
		{"invalid domain", "Domain=\"example.org\"", "SID=old"},
		{"foreign deletion", "Max-Age=0; Domain=example.org", "SID=old"},
		{"narrow deletion", "Max-Age=0; Path=/youtubei/v1/search", "SID=old"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cookie, err := http.ParseSetCookie("SID=new; " + tc.attributes)
			if err != nil {
				t.Fatal(err)
			}
			if got := parseCookies("SID=old").merge([]*http.Cookie{cookie}, now); got.header() != tc.want {
				t.Fatal("unexpected cookie after rotation")
			}
		})
	}
}

func rotationReply(code int, body, rotation string) (*http.Response, error) {
	return &http.Response{
		StatusCode: code, Header: http.Header{"Set-Cookie": {rotation}},
		Body: io.NopCloser(strings.NewReader(body)),
	}, nil
}

func TestCookieInterleavedRenewals(t *testing.T) {
	for _, saved := range []bool{false, true} {
		name := "config"
		if saved {
			name = "stored"
		}
		t.Run(name, func(t *testing.T) {
			h := plugintest.New(t)
			h.Config = map[string]string{"cookie": "SID=original"}
			if saved {
				h.KV["cookie"] = []byte("SID=original; PREF=filtered")
			}
			c := new(pluginsdk.Context)
			var slow, fast provider
			for _, p := range []*provider{&slow, &fast} {
				if err := p.initPlugin(c, ""); err != nil {
					t.Fatal(err)
				}
			}
			n := 0
			h.Transport = transport(func(req *http.Request) (*http.Response, error) {
				n++
				if req.Header.Get("Cookie") != "SID=original" {
					t.Fatal("requests did not share initial session")
				}
				if n == 1 {
					if err := fast.post("search", map[string]any{}, &searchResponse{}); err != nil {
						t.Fatal(err)
					}
					return rotationReply(200, signedIn, "HSID=late")
				}
				return rotationReply(200, signedIn, "SID=winner")
			})
			if _, err := slow.Status(c); err != errSessionChanged {
				t.Fatal("reported stale status")
			}
			if n != 2 || parseCookies(string(h.KV["cookie"])).header() != "SID=winner" {
				t.Fatal("late response modified newer credentials")
			}
		})
	}
}

func TestCookieExpiredDuringRequest(t *testing.T) {
	h := plugintest.New(t)
	h.KV["cookie"] = []byte("SID=old")
	call(t, h, "init", nil, nil)
	expired := sha256.Sum256(h.KV["cookie"])
	h.Transport = transport(func(req *http.Request) (*http.Response, error) {
		h.KV["expired"] = expired[:]
		return rotationReply(200, signedIn, "SID=late")
	})
	call(t, h, "provider.search", map[string]any{"keyword": "Song", "limit": 1}, nil)
	if parseCookies(string(h.KV["cookie"])).header() != "SID=old" || !bytes.Equal(h.KV["expired"], expired[:]) {
		t.Fatal("in-flight renewal revived expired credentials")
	}
}

func TestCookieRejectsGuestAndErrorRotations(t *testing.T) {
	for _, tc := range []struct {
		name, session, body string
		code                int
		wantErr             bool
	}{
		{"anonymous", "", signedIn, 200, false},
		{"expired", "expired", signedIn, 200, false},
		{"guest", "active", guest, 200, false},
		{"logged out", "active", `{"responseContext":{"mainAppWebResponseContext":{"loggedOut":true}}}`, 200, false},
		{"error payload", "active", `{"error":{"code":400}}`, 200, false},
		{"malformed", "active", "{", 200, true},
		{"trailing", "active", signedIn + "{", 200, true},
		{"null", "active", "null", 200, true},
		{"denied", "active", signedIn, 401, true},
		{"forbidden", "active", signedIn, 403, true},
		{"rate limit", "active", signedIn, 429, true},
		{"server error", "active", signedIn, 500, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := plugintest.New(t)
			const original = "SAPISID=test"
			if tc.session != "" {
				h.KV["cookie"] = []byte(original)
			}
			digest := sha256.Sum256([]byte(original))
			if tc.session == "expired" {
				h.KV["expired"] = digest[:]
			}
			call(t, h, "init", nil, nil)
			h.Transport = transport(func(req *http.Request) (*http.Response, error) {
				for _, key := range []string{"Cookie", "Authorization", "X-Origin"} {
					if (req.Header.Get(key) != "") != (tc.session == "active") {
						t.Fatal("unexpected session headers")
					}
				}
				return rotationReply(tc.code, tc.body, "SAPISID=rotation")
			})
			err := h.Call("provider.search", map[string]any{"keyword": "Song", "limit": 1}, nil, nil)
			if (err != nil) != tc.wantErr {
				t.Fatal("unexpected request result")
			}
			if saved, found := h.KV["cookie"]; found != (tc.session != "") || found && string(saved) != original {
				t.Fatal("unexpected credential update")
			}
			if bytes.Equal(h.KV["expired"], digest[:]) != (tc.session == "expired") {
				t.Fatal("unexpected expiration change")
			}
		})
	}
}

func TestCookiePlayerResponse(t *testing.T) {
	h := plugintest.New(t)
	h.KV["cookie"] = []byte("SID=original")
	var p provider
	if err := p.initPlugin(new(pluginsdk.Context), ""); err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"LOGIN_REQUIRED", "OK"} {
		h.Transport = transport(func(req *http.Request) (*http.Response, error) {
			return rotationReply(200, `{"playabilityStatus":{"status":"`+status+`"},"videoDetails":{"title":"fixture"}}`, "SID=rotated")
		})
		var response playerResponse
		if err := p.post("player", map[string]any{}, &response); err != nil {
			t.Fatal(err)
		}
		if response.VideoDetails.Title != "fixture" || (parseCookies(string(h.KV["cookie"])).header() == "SID=rotated") != (status == "OK") {
			t.Fatal("incorrect player response or session")
		}
	}
}

func TestScopedSessionRotation(t *testing.T) {
	set := parseCookies(".youtube.com\tTRUE\t/\tTRUE\t0\tSAPISID\tparent\nmusic.youtube.com\tFALSE\t/\tTRUE\t0\tSAPISID\thost")
	rotate := func(value string) {
		c, err := http.ParseSetCookie(value)
		if err != nil {
			t.Fatal(err)
		}
		set = parseCookies(set.merge([]*http.Cookie{c}, time.Now()).credential())
	}
	rotate("SAPISID=api; Path=/youtubei/v1")
	if set.forPath("/").header() != "SAPISID=host" || set.forPath(musicAPIPath).header() != "SAPISID=api" {
		t.Fatal("wrong cookie scope after reload")
	}
	rotate("SAPISID=; Max-Age=0; Path=/youtubei/v1")
	if set.forPath(musicAPIPath).header() != "SAPISID=host" {
		t.Fatal("API deletion lost root cookie")
	}
	rotate("SAPISID=; Max-Age=0; Path=/")
	if set.forPath("/").header() != "SAPISID=parent" {
		t.Fatal("host deletion lost domain cookie")
	}
}

func TestSingleLineSuccessiveRotations(t *testing.T) {
	set := parseCookies("SID=old; HSID=old; SSID=old")
	for _, line := range []string{"SID=first", "HSID=second", "SSID=; Max-Age=0"} {
		c, err := http.ParseSetCookie(line + "; Domain=.youtube.com; Path=/")
		if err != nil {
			t.Fatal(err)
		}
		set = parseCookies(set.merge([]*http.Cookie{c}, time.Now()).credential())
	}
	if set.forPath("/").header() != "SID=first; HSID=second" {
		t.Fatal("old single-line values masked domain rotation")
	}
}
