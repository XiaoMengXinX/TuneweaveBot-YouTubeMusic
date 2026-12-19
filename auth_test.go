package main

import (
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
			t.Fatalf("unexpected Cookie or destination: %q want %q", req.Header.Get("Cookie"), expected)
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
	if string(h.KV["cookie"]) != "SID=new" {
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
		if !status.Authenticated || string(h.KV["cookie"]) != "SID=active" {
			t.Fatal("lost previous credential")
		}
	}
	if err := h.Call("auth.apply", map[string]string{"credential": ""}, nil, nil); err == nil || string(h.KV["cookie"]) != "SID=active" {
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
	call(t, h, "auth.submit", map[string]string{"key": "cookie", "token": file}, &state)
	if state.State != pluginsdk.AuthSuccess || state.Credential != want {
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
		if got := cookieAuthorization(tc.raw, now); got != tc.want {
			t.Error("unexpected session authorization")
		}
	}
}

func TestFailedLoginDoesNotPersistResponseCookieRotation(t *testing.T) {
	h := plugintest.New(t)
	h.Config = map[string]string{"cookie": "SID=old"}
	h.KV["cookie"] = []byte("SID=old")
	call(t, h, "init", nil, nil)
	h.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("Cookie") != "SID=candidate" {
			t.Fatalf("login validation used the stored cookie: %q", req.Header.Get("Cookie"))
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Set-Cookie": {"SID=candidate-rotation; Path=/youtubei/v1; Domain=.youtube.com"}},
			Body:       io.NopCloser(strings.NewReader(guest)),
		}, nil
	})
	var state pluginsdk.AuthState
	call(t, h, "auth.submit", map[string]string{"key": "cookie", "token": "SID=candidate"}, &state)
	if state.State != pluginsdk.AuthExpired || string(h.KV["cookie"]) != "SID=old" || len(h.KV) != 1 {
		t.Fatalf("failed login changed shared credentials: state=%+v kv=%v", state, h.KV)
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
