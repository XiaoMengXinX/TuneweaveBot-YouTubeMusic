package main

import (
	"errors"
	"net/http"
	"strings"

	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk"
)

const oauthCredential = "oauth:youtube"

func (*provider) Begin(*pluginsdk.Context, string) (*pluginsdk.AuthChallenge, error) {
	return &pluginsdk.AuthChallenge{
		Type: pluginsdk.AuthToken, Key: "cookie",
		Content: "请提交music.youtube.com的Cookie，仅在可信的私密会话中操作。",
	}, nil
}

func cleanCookie(raw string) string {
	raw = strings.TrimSpace(strings.Trim(strings.TrimSpace(raw), "`"))
	if prefix, value, ok := strings.Cut(raw, ":"); ok && strings.EqualFold(prefix, "Cookie") {
		raw = strings.TrimSpace(value)
	}
	return strings.TrimSuffix(raw, ";")
}

func validCookieHeader(raw string) bool {
	if strings.ContainsAny(raw, "\r\n") {
		return false
	}
	_, err := http.ParseCookie(raw)
	return err == nil
}

func (p *provider) Submit(_ *pluginsdk.Context, key, token string) (*pluginsdk.AuthState, error) {
	candidate := *p
	switch key {
	case "cookie":
		candidate.oauth = false
		candidate.cookie = cleanCookie(token)
		if !validCookieHeader(candidate.cookie) {
			return &pluginsdk.AuthState{State: pluginsdk.AuthExpired}, nil
		}
	case oauthCredential:
		candidate.oauth, candidate.cookie = true, ""
	default:
		return nil, pluginsdk.Fail(pluginsdk.CodeInvalidRequest, "未知的登录请求")
	}
	state, err := candidate.loginState()
	if err != nil {
		return nil, err
	}
	if state != pluginsdk.AuthSuccess || candidate.oauth {
		return &pluginsdk.AuthState{State: state}, nil
	}
	return &pluginsdk.AuthState{
		State: pluginsdk.AuthSuccess, Credential: candidate.cookie,
		Persist: &pluginsdk.Persist{Section: providerName, Key: "cookie"},
	}, nil
}

func (p *provider) Apply(c *pluginsdk.Context, credential string) error {
	if credential == oauthCredential {
		p.oauth, p.cookie = true, ""
		return nil
	}
	if !validCookieHeader(credential) {
		return pluginsdk.Fail(pluginsdk.CodeInvalidRequest, "YouTube Music Cookie格式错误")
	}
	if err := c.KVSet("cookie", []byte(credential)); err != nil {
		return errors.New("YouTube Music凭据保存失败")
	}
	p.cookie = credential
	p.oauth = false
	return nil
}

func (p *provider) Status(*pluginsdk.Context) (pluginsdk.AuthStatus, error) {
	if !p.oauth && p.cookie == "" {
		return pluginsdk.AuthStatus{}, nil
	}
	state, err := p.loginState()
	return pluginsdk.AuthStatus{Authenticated: state == pluginsdk.AuthSuccess}, err
}

// 访客也能搜索，只有服务端的登录标志能确认凭据有效。
func (p *provider) loginState() (string, error) {
	var result struct {
		ResponseContext struct {
			ServiceTrackingParams     []struct{ Params []struct{ Key, Value string } }
			MainAppWebResponseContext struct{ LoggedOut *bool }
		}
	}
	if err := p.post("search", map[string]any{"query": "test", "params": songsFilter}, &result); err != nil {
		if errors.Is(err, errInsufficientScope) {
			return pluginsdk.AuthInsufficientScope, nil
		}
		if e, ok := errors.AsType[*pluginsdk.Error](err); ok && e.Code == pluginsdk.CodeAuthRequired {
			return pluginsdk.AuthExpired, nil
		}
		return "", err
	}
	if loggedOut := result.ResponseContext.MainAppWebResponseContext.LoggedOut; loggedOut != nil {
		if *loggedOut {
			return pluginsdk.AuthExpired, nil
		}
		return pluginsdk.AuthSuccess, nil
	}
	for _, service := range result.ResponseContext.ServiceTrackingParams {
		for _, param := range service.Params {
			if param.Key == "logged_in" {
				switch param.Value {
				case "0":
					return pluginsdk.AuthExpired, nil
				case "1":
					return pluginsdk.AuthSuccess, nil
				}
			}
		}
	}
	return "", errors.New("YouTube Music未返回登录状态")
}
