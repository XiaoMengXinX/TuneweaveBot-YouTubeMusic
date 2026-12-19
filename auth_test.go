package main

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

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
	expected = candidate
	var state pluginsdk.AuthState
	call(t, h, "auth.submit", map[string]string{"key": "cookie", "token": " Cookie: " + candidate + ";"}, &state)
	if state.State != pluginsdk.AuthSuccess || state.Credential != candidate || state.Persist == nil || state.Persist.Section != "youtubemusic" || state.Persist.Key != "cookie" {
		t.Fatal("missing login or persist data")
	}
	checkActive("SID=config")
	if len(h.KV) != 0 {
		t.Fatal("submit wrote credentials before apply")
	}
	call(t, h, "auth.apply", map[string]string{"credential": state.Credential}, nil)
	checkActive(candidate)
	if string(h.KV["cookie"]) != candidate {
		t.Fatal("missing saved credential")
	}
	call(t, h, "init", map[string]string{"credential": "SID=replayed"}, nil)
	checkActive("SID=replayed")
	call(t, h, "init", nil, nil)
	checkActive("SID=config")
	h.Config = nil
	call(t, h, "init", nil, nil)
	checkActive(candidate)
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

func TestOAuthLogin(t *testing.T) {
	h := plugintest.New(t)
	h.KV["cookie"] = []byte("SID=active")
	call(t, h, "init", nil, nil)
	oauth := true
	h.Transport = transport(func(req *http.Request) (*http.Response, error) {
		auth, cookie := req.Header.Get("Authorization"), req.Header.Get("Cookie")
		if oauth {
			if auth != "Tuneweave YouTube" || cookie != "" {
				t.Fatal("expected only the host authorization marker")
			}
		} else if cookie != "SID=active" || auth != "" {
			t.Fatal("lost active Cookie")
		}
		return reply(signedIn)
	})
	var state pluginsdk.AuthState
	call(t, h, "auth.submit", map[string]string{"key": oauthCredential}, &state)
	if state.State != pluginsdk.AuthSuccess || state.Persist != nil || state.Credential != "" {
		t.Fatal("unexpected OAuth validation result")
	}
	oauth = false
	var status pluginsdk.AuthStatus
	call(t, h, "auth.status", nil, &status)
	oauth = true
	for _, action := range []string{"auth.apply", "init"} {
		call(t, h, action, map[string]string{"credential": oauthCredential}, nil)
		call(t, h, "auth.status", nil, &status)
		if !status.Authenticated || string(h.KV["cookie"]) != "SID=active" {
			t.Fatal("OAuth login lost or overwrote Cookie")
		}
	}
}

func TestOAuthScopeRejection(t *testing.T) {
	h := plugintest.New(t)
	call(t, h, "init", map[string]string{"credential": oauthCredential}, nil)
	for _, tc := range []struct{ body, want string }{
		{`{"error":{"details":[{"reason":"ACCESS_TOKEN_SCOPE_INSUFFICIENT"}]}}`, pluginsdk.AuthInsufficientScope},
		{`{"error":{"details":[{"reason":"PERMISSION_DENIED"}]}}`, pluginsdk.AuthExpired},
	} {
		h.Transport = transport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 403, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		})
		var state pluginsdk.AuthState
		call(t, h, "auth.submit", map[string]string{"key": oauthCredential}, &state)
		if state.State != tc.want || state.Credential != "" || state.Persist != nil {
			t.Fatalf("unexpected authorization result: %s", state.State)
		}
		var status pluginsdk.AuthStatus
		call(t, h, "auth.status", nil, &status)
		if status.Authenticated {
			t.Fatal("rejected OAuth still active")
		}
		err := h.Call("provider.search", map[string]any{"keyword": "test", "limit": 1}, nil, nil)
		if e, ok := errors.AsType[*pluginsdk.Error](err); !ok || e.Code != pluginsdk.CodeAuthRequired {
			t.Fatalf("unexpected search error: %v", err)
		}
	}
}
