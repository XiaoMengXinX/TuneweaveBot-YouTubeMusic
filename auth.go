package main

import (
	"crypto/sha256"
	"errors"

	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk"
)

func (*provider) Begin(*pluginsdk.Context, string) (*pluginsdk.AuthChallenge, error) {
	return &pluginsdk.AuthChallenge{
		Type: pluginsdk.AuthToken, Key: "cookie",
		Content: "请提交music.youtube.com的Cookie，或只含YouTube条目的Netscape cookies.txt内容。",
	}, nil
}

func (p *provider) Submit(c *pluginsdk.Context, key, token string) (*pluginsdk.AuthState, error) {
	if key != "cookie" {
		return nil, pluginsdk.Fail(pluginsdk.CodeInvalidRequest, "未知的登录请求")
	}
	candidate := *p
	candidate.allowRenewal = false
	candidate.cookie = cleanCookie(token)
	if !validCookieHeader(candidate.cookie) {
		return &pluginsdk.AuthState{State: pluginsdk.AuthExpired}, nil
	}
	status, err := candidate.checkCookie()
	if err != nil {
		return nil, err
	}
	if !status.Authenticated {
		return &pluginsdk.AuthState{State: pluginsdk.AuthExpired}, nil
	}
	return &pluginsdk.AuthState{
		State: pluginsdk.AuthSuccess, Credential: candidate.cookie,
		Persist: &pluginsdk.Persist{Section: providerName, Key: "cookie"},
	}, nil
}

func (p *provider) Apply(c *pluginsdk.Context, credential string) error {
	credential = cleanCookie(credential)
	if !validCookieHeader(credential) {
		return pluginsdk.Fail(pluginsdk.CodeInvalidRequest, "YouTube Music Cookie格式错误")
	}
	if err := c.KVSet("cookie", []byte(credential)); err != nil {
		return errors.New("YouTube Music凭据保存失败")
	}
	p.cookie = credential
	return c.KVDelete("expired")
}

// 访客也能搜索，只有服务端的登录标志能确认Cookie状态。
func (p *provider) Status(c *pluginsdk.Context) (pluginsdk.AuthStatus, error) {
	if err := p.syncCookieFromKV(); err != nil {
		return pluginsdk.AuthStatus{}, err
	}
	if p.cookie == "" {
		return pluginsdk.AuthStatus{}, nil
	}
	status, err := p.checkCookie()
	if err != nil {
		return status, err
	}
	if status.Authenticated {
		return status, c.KVDelete("expired")
	}
	digest := sha256.Sum256([]byte(p.cookie))
	return status, c.KVSet("expired", digest[:])
}

func (p *provider) checkCookie() (pluginsdk.AuthStatus, error) {
	var result struct {
		ResponseContext struct {
			ServiceTrackingParams     []struct{ Params []struct{ Key, Value string } }
			MainAppWebResponseContext struct{ LoggedOut *bool }
		}
	}
	if err := p.musicRequest("search", map[string]any{"query": "test", "params": songsFilter}, "", &result); err != nil {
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
