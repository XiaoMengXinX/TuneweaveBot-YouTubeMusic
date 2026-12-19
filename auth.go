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

func (p *provider) Submit(c *pluginsdk.Context, key, token string) (*pluginsdk.AuthState, error) {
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
	status, err := candidate.Status(c)
	if err != nil {
		return nil, err
	}
	if !status.Authenticated {
		return &pluginsdk.AuthState{State: pluginsdk.AuthExpired}, nil
	}
	if candidate.oauth {
		return &pluginsdk.AuthState{State: pluginsdk.AuthSuccess}, nil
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

// 访客也能搜索，只有服务端的登录标志能确认凭据有效。
func (p *provider) Status(*pluginsdk.Context) (pluginsdk.AuthStatus, error) {
	if !p.oauth && p.cookie == "" {
		return pluginsdk.AuthStatus{}, nil
	}
	var result struct {
		ResponseContext struct {
			ServiceTrackingParams     []struct{ Params []struct{ Key, Value string } }
			MainAppWebResponseContext struct{ LoggedOut *bool }
		}
	}
	if err := p.post("search", map[string]any{"query": "test", "params": songsFilter}, &result); err != nil {
		if e, ok := errors.AsType[*pluginsdk.Error](err); ok && e.Code == pluginsdk.CodeAuthRequired {
			return pluginsdk.AuthStatus{}, nil
		}
		return pluginsdk.AuthStatus{}, err
	}
	if loggedOut := result.ResponseContext.MainAppWebResponseContext.LoggedOut; loggedOut != nil {
		return pluginsdk.AuthStatus{Authenticated: !*loggedOut}, nil
	}
	for _, service := range result.ResponseContext.ServiceTrackingParams {
		for _, param := range service.Params {
			if param.Key == "logged_in" && (param.Value == "0" || param.Value == "1") {
				return pluginsdk.AuthStatus{Authenticated: param.Value == "1"}, nil
			}
		}
	}
	return pluginsdk.AuthStatus{}, errors.New("YouTube Music未返回登录状态")
}
