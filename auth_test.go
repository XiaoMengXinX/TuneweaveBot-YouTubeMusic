package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk"
	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk/plugintest"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func reply(body string) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func call(t *testing.T, h *plugintest.Host, action string, in, out any) {
	t.Helper()
	if err := h.Call(action, in, nil, out); err != nil {
		t.Fatalf("%s: %v", action, err)
	}
}

const signedIn = `{"responseContext":{"serviceTrackingParams":[{"params":[{"key":"logged_in","value":"1"}]}]}}`
const guest = `{"responseContext":{"serviceTrackingParams":[{"params":[{"key":"logged_in","value":"0"}]}]}}`

func TestCookieLogin(t *testing.T) {
	h := plugintest.New(t)
	h.Config = map[string]string{"cookie": "SID=config"}
	expected := "SID=config"
	h.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Scheme != "https" || req.URL.Host != "music.youtube.com" || req.Header.Get("Cookie") != expected {
			t.Fatal("unexpected Cookie or destination")
		}
		return reply(signedIn)
	})
	checkActive := func(want string) {
		t.Helper()
		expected = want
		var status pluginsdk.AuthStatus
		call(t, h, "auth.status", nil, &status)
		if !status.Authenticated {
			t.Fatal("missing active login")
		}
	}
	call(t, h, "init", nil, nil)
	checkActive("SID=config")
	for _, mode := range []string{"", "token"} {
		var prompt pluginsdk.AuthChallenge
		call(t, h, "auth.begin", map[string]string{"mode": mode}, &prompt)
		if prompt.Type != pluginsdk.AuthToken || prompt.Key != "cookie" || prompt.Content == "" {
			t.Fatalf("unexpected challenge %+v", prompt)
		}
	}
	const candidate = "SID=new; PREF=hl=en"
	expected = "SID=new"
	var state pluginsdk.AuthState
	call(t, h, "auth.submit", map[string]string{"key": "cookie", "token": " Cookie: " + candidate + ";"}, &state)
	if state.State != pluginsdk.AuthSuccess || state.Credential != "SID=new" || state.Persist == nil || state.Persist.Section != "youtubemusic" || state.Persist.Key != "cookie" {
		t.Fatal("missing login or persist data")
	}
	checkActive("SID=config")
	if len(h.KV) != 0 {
		t.Fatal("submit wrote credentials before apply")
	}
	call(t, h, "auth.apply", map[string]string{"credential": state.Credential}, nil)
	checkActive("SID=new")
	if parseCookies(string(h.KV["cookie"])).header() != "SID=new" {
		t.Fatal("missing saved credential")
	}
	call(t, h, "init", map[string]string{"credential": "SID=replayed"}, nil)
	checkActive("SID=new")
	call(t, h, "init", nil, nil)
	checkActive("SID=new")
	h.Config = nil
	call(t, h, "init", nil, nil)
	checkActive("SID=new")
}

func TestFailedLoginKeepsCookie(t *testing.T) {
	h := plugintest.New(t)
	h.KV["cookie"] = []byte("SID=active")
	call(t, h, "init", nil, nil)
	h.Transport = transport(func(req *http.Request) (*http.Response, error) {
		switch req.Header.Get("Cookie") {
		case "SID=active":
			return reply(signedIn)
		case "SID=expired":
			return reply(guest)
		case "SID=unknown":
			return reply(`{}`)
		case "SID=denied":
			return &http.Response{StatusCode: 401}, nil
		case "SID=busy":
			return &http.Response{StatusCode: 429}, nil
		case "SID=redirect":
			return &http.Response{StatusCode: 307, Header: http.Header{"Location": {"https://example.org/"}}}, nil
		case "SID=offline":
			return nil, errors.New("SID=offline")
		default:
			t.Fatal("invalid credential sent")
		}
		return nil, nil
	})
	for _, tc := range []struct {
		input   string
		wantErr bool
	}{
		{"", false}, {"malformed", false}, {"SID=a\r\nTest: injected", false}, {"SID=expired", false}, {"SID=denied", false},
		{"SID=busy", true}, {"SID=redirect", true}, {"SID=offline", true}, {"SID=unknown", true},
	} {
		var state pluginsdk.AuthState
		err := h.Call("auth.submit", map[string]string{"key": "cookie", "token": tc.input}, nil, &state)
		if (err != nil) != tc.wantErr || err != nil && strings.Contains(err.Error(), "SID=") {
			t.Fatalf("unexpected or sensitive error: %v", err)
		}
		if err == nil && state.State != pluginsdk.AuthExpired || state.Persist != nil || state.Credential != "" {
			t.Fatal("invalid credential accepted")
		}
		var status pluginsdk.AuthStatus
		call(t, h, "auth.status", nil, &status)
		if !status.Authenticated || parseCookies(string(h.KV["cookie"])).header() != "SID=active" {
			t.Fatal("lost previous credential")
		}
	}
	if err := h.Call("auth.apply", map[string]string{"credential": ""}, nil, nil); err == nil || parseCookies(string(h.KV["cookie"])).header() != "SID=active" {
		t.Fatal("empty apply overwrote credential")
	}
}

func TestNetscapeLogin(t *testing.T) {
	const file = "# Netscape HTTP Cookie File\r\n" +
		"#HttpOnly_.youtube.com\tTRUE\t/\tTRUE\t0\tSAPISID\tmain\r\n" +
		"music.youtube.com\tFALSE\t/youtubei/v1\tTRUE\t0\tSID\tsession\r\n" +
		".youtube.com\tTRUE\t/\tFALSE\t1\tOLD\texpired\r\n" +
		"youtube.com\tFALSE\t/\tTRUE\t0\tPRIVATE\thostonly\r\n" +
		".youtube.com\tTRUE\t/watch\tTRUE\t0\tWATCH\totherpath\r\n" +
		".youtube.com.example.org\tTRUE\t/\tTRUE\t0\tOTHER\totherdomain\r\n" +
		".youtube.com\tTRUE\t/\tTRUE\t0\tEMPTY\t\r\n"
	h := plugintest.New(t)
	call(t, h, "init", nil, nil)
	const want = "SAPISID=main; SID=session"
	h.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "music.youtube.com" || req.Header.Get("Cookie") != want || req.Header.Get("X-Origin") != origin || !strings.HasPrefix(req.Header.Get("Authorization"), "SAPISIDHASH ") {
			t.Fatal("incorrect music session")
		}
		return reply(signedIn)
	})
	var state pluginsdk.AuthState
	call(t, h, "auth.submit", map[string]string{"key": "cookie", "token": strings.TrimSpace(file)}, &state)
	if state.State != pluginsdk.AuthSuccess || parseCookies(state.Credential).header() != want {
		t.Fatal("unexpected cookies.txt import")
	}
	h.Config = map[string]string{"cookie": ".youtube.com\tTRUE\t/\tTRUE\t1\tSID\texpired"}
	if err := h.Call("init", nil, nil, nil); err == nil {
		t.Fatal("ignored invalid configured cookie")
	}
}

func TestCookieAuthorization(t *testing.T) {
	now := time.Unix(1700000000, 0)
	const mainHash = "SAPISIDHASH 1700000000_2f2e00c79617cc231f801dcdfbcef7f8d2e43dc1"
	const firstHash = "SAPISID1PHASH 1700000000_3cd9d0db2c031e60eea1a5f463f0f9fd05f618c5"
	const thirdHash = "1700000000_c7dd430b9e1e7bb94ab67606d186af3c80514a4c"
	for _, tc := range []struct{ raw, want string }{
		{"SID=visitor", ""},
		{"SAPISID=main; __Secure-1PAPISID=first; __Secure-3PAPISID=third", mainHash + " " + firstHash + " SAPISID3PHASH " + thirdHash},
		{"__Secure-3PAPISID=third", "SAPISIDHASH " + thirdHash + " SAPISID3PHASH " + thirdHash},
	} {
		if got := parseCookies(tc.raw).authorization(now); got != tc.want {
			t.Error("unexpected session authorization")
		}
	}
}

func TestExpiredSessionUsesGuestRequests(t *testing.T) {
	h := plugintest.New(t)
	h.Config = map[string]string{"cookie": "SID=old"}
	call(t, h, "init", nil, nil)
	want := "SID=old"
	code := 403
	h.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Cookie") != want {
			t.Fatalf("unexpected cookie, expected %q", want)
		}
		if code != 200 {
			return &http.Response{StatusCode: code}, nil
		}
		return reply(guest)
	})
	if err := h.Call("auth.status", nil, nil, nil); err == nil || len(h.KV) != 0 {
		t.Fatal("403 should not change the session")
	}
	code = 200
	call(t, h, "auth.status", nil, nil)
	call(t, h, "init", nil, nil)
	want = ""
	query := map[string]any{"keyword": "Song", "limit": 1}
	call(t, h, "provider.search", query, nil)
	want = "SID=old"
	call(t, h, "auth.status", nil, nil)
	want = "SID=new"
	call(t, h, "auth.apply", map[string]string{"credential": want}, nil)
	call(t, h, "provider.search", query, nil)
}

func TestSubmitCookieRotation(t *testing.T) {
	for _, tc := range []struct {
		name, body, rotation, want string
		wantErr                    bool
	}{
		{"verified", signedIn, "SID=rotated", "SID=rotated", false},
		{"deleted", signedIn, "SID=; Max-Age=0", "", false},
		{"guest", guest, "SID=rotated", "", false},
		{"unknown", "{}", "SID=rotated", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := plugintest.New(t)
			h.KV["cookie"] = []byte("SID=previous")
			h.KV["expired"] = []byte("marker")
			call(t, h, "init", nil, nil)
			h.Transport = transport(func(r *http.Request) (*http.Response, error) {
				if r.Header.Get("Cookie") != "SID=candidate" {
					t.Fatal("unexpected validation cookie")
				}
				return rotationReply(200, tc.body, tc.rotation)
			})
			var state pluginsdk.AuthState
			err := h.Call("auth.submit", map[string]string{"key": "cookie", "token": "SID=candidate"}, nil, &state)
			if (err != nil) != tc.wantErr || parseCookies(state.Credential).header() != tc.want || (state.Persist != nil) != (tc.want != "") {
				t.Fatal("unexpected candidate credential")
			}
			if err == nil && (tc.want == "" && state.State != pluginsdk.AuthExpired || tc.want != "" && state.State != pluginsdk.AuthSuccess) {
				t.Fatal("unexpected candidate result")
			}
			if parseCookies(string(h.KV["cookie"])).header() != "SID=previous" || string(h.KV["expired"]) != "marker" {
				t.Fatal("validation changed shared state")
			}
			if tc.want != "" {
				call(t, h, "auth.apply", map[string]string{"credential": state.Credential}, nil)
				if parseCookies(string(h.KV["cookie"])).header() != tc.want || len(h.KV) != 1 {
					t.Fatal("verified rotation not applied")
				}
			}
		})
	}
}

func TestCookieDeleteLastAndRestart(t *testing.T) {
	h := plugintest.New(t)
	h.Config = map[string]string{"cookie": "SID=config"}
	call(t, h, "init", nil, nil)
	h.Transport = transport(func(req *http.Request) (*http.Response, error) {
		return rotationReply(200, signedIn, "SID=; Max-Age=0")
	})
	call(t, h, "provider.search", map[string]any{"keyword": "Song", "limit": 1}, nil)
	if saved, found := h.KV["cookie"]; !found || len(saved) != 0 {
		t.Fatal("missing deletion in KV")
	}
	h.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("Cookie") != "" {
			t.Fatal("deleted session was restored")
		}
		return rotationReply(200, signedIn, "SID=ignored")
	})
	for _, credential := range []string{"SID=replayed", ""} {
		call(t, h, "init", map[string]string{"credential": credential}, nil)
		var status pluginsdk.AuthStatus
		call(t, h, "auth.status", nil, &status)
		call(t, h, "provider.search", map[string]any{"keyword": "Song", "limit": 1}, nil)
		if status.Authenticated || len(h.KV["cookie"]) != 0 {
			t.Fatal("guest request restored deleted session")
		}
	}
}

func TestCookieStatusRotation(t *testing.T) {
	for _, tc := range []struct {
		name, body               string
		code                     int
		wantErr, expired, active bool
	}{
		{"guest", guest, 200, false, true, false},
		{"unauthorized", signedIn, 401, false, true, false},
		{"unknown", "{}", 200, true, false, false},
		{"forbidden", signedIn, 403, true, false, false},
		{"verified", signedIn, 200, false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := plugintest.New(t)
			h.KV["cookie"] = []byte("SID=original")
			digest := sha256.Sum256(h.KV["cookie"])
			if tc.active {
				h.KV["expired"] = digest[:]
			}
			call(t, h, "init", nil, nil)
			h.Transport = transport(func(req *http.Request) (*http.Response, error) {
				if req.Header.Get("Cookie") != "SID=original" {
					t.Fatal("status did not check original credential")
				}
				return rotationReply(tc.code, tc.body, "SID=rotated")
			})
			var status pluginsdk.AuthStatus
			err := h.Call("auth.status", nil, nil, &status)
			if (err != nil) != tc.wantErr || status.Authenticated != tc.active {
				t.Fatal("unexpected login status")
			}
			want := "SID=original"
			if tc.active {
				want = "SID=rotated"
			}
			if parseCookies(string(h.KV["cookie"])).header() != want || bytes.Equal(h.KV["expired"], digest[:]) != tc.expired {
				t.Fatal("incorrect stored session or expiration marker")
			}
		})
	}
}

func TestCookieLateStatusKeepsNewerExpiration(t *testing.T) {
	for _, body := range []string{signedIn, guest} {
		h := plugintest.New(t)
		h.KV["cookie"] = []byte("SID=first")
		call(t, h, "init", nil, nil)
		digest := sha256.Sum256([]byte("SID=second"))
		h.Transport = transport(func(req *http.Request) (*http.Response, error) {
			h.KV["cookie"] = []byte("SID=second")
			h.KV["expired"] = digest[:]
			return rotationReply(200, body, "SID=late")
		})
		if err := h.Call("auth.status", nil, nil, nil); err == nil {
			t.Fatal("reported stale status")
		}
		if parseCookies(string(h.KV["cookie"])).header() != "SID=second" || !bytes.Equal(h.KV["expired"], digest[:]) {
			t.Fatal("late status changed newer session")
		}
	}
}

func TestVerifiedHomepageRotation(t *testing.T) {
	h := plugintest.New(t)
	const raw = "music.youtube.com\tFALSE\t/\tTRUE\t0\tLOGIN_INFO\tlogin\n" +
		"music.youtube.com\tFALSE\t/youtubei/v1\tTRUE\t0\tSID\tapi\n" +
		".youtube.com\tTRUE\t/\tTRUE\t0\tSIDCC\told"
	call(t, h, "init", map[string]string{"credential": raw}, nil)
	pages := 0
	h.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "music.youtube.com" {
			t.Fatal("incorrect refresh origin")
		}
		if req.Method == http.MethodGet {
			pages++
			if req.URL.Path != "/" || req.Header.Get("Cookie") != "LOGIN_INFO=login; SIDCC=old" || req.Header.Get("Authorization") != "" {
				t.Fatal("incorrect homepage session scope")
			}
			return rotationReply(200, "", "SIDCC=new; Path=/; Domain=.youtube.com; Max-Age=120")
		}
		if _, err := req.Cookie("SID"); err != nil {
			t.Fatal("lost API cookie")
		}
		if pages > 0 {
			if c, err := req.Cookie("SIDCC"); err != nil || c.Value != "new" {
				t.Fatal("rotation missing after reload")
			}
		}
		return reply(signedIn)
	})
	var status pluginsdk.AuthStatus
	call(t, h, "auth.status", nil, &status)
	if pages != 1 || !status.Authenticated {
		t.Fatal("expected successful refresh")
	}
	call(t, h, "init", map[string]string{"credential": raw}, nil)
	call(t, h, "provider.search", map[string]any{"keyword": "test", "limit": 1}, nil)
	if pages != 1 {
		t.Fatal("normal API request refreshed homepage")
	}
}

func TestSubmitHomepageRotation(t *testing.T) {
	h := plugintest.New(t)
	h.KV["cookie"] = []byte("SID=previous")
	call(t, h, "init", nil, nil)
	h.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodGet {
			return rotationReply(200, "", "SIDCC=new; Domain=.youtube.com")
		}
		return reply(signedIn)
	})
	var state pluginsdk.AuthState
	call(t, h, "auth.submit", map[string]string{"key": "cookie", "token": "LOGIN_INFO=login; SIDCC=old"}, &state)
	if state.State != pluginsdk.AuthSuccess || string(h.KV["cookie"]) != "SID=previous" {
		t.Fatal("candidate session changed shared state")
	}
	call(t, h, "auth.apply", map[string]string{"credential": state.Credential}, nil)
	if parseCookies(string(h.KV["cookie"])).header() != "LOGIN_INFO=login; SIDCC=new" {
		t.Fatal("missing homepage rotation")
	}
}
