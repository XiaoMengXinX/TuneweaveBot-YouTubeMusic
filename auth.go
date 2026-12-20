package main

import (
	"errors"
	"net/http"
	"slices"
	"time"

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
	candidate := parseCookies(token)
	if len(candidate) == 0 {
		return &pluginsdk.AuthState{State: pluginsdk.AuthExpired}, nil
	}
	verified, active, err := p.checkCookie(candidate)
	if err != nil {
		return nil, err
	}
	if !active || len(verified) == 0 {
		return &pluginsdk.AuthState{State: pluginsdk.AuthExpired}, nil
	}
	return &pluginsdk.AuthState{
		State: pluginsdk.AuthSuccess, Credential: verified.credential(),
		Persist: &pluginsdk.Persist{Section: providerName, Key: "cookie"},
	}, nil
}

func (p *provider) Apply(c *pluginsdk.Context, credential string) error {
	cookies := parseCookies(credential)
	if len(cookies) == 0 {
		return pluginsdk.Fail(pluginsdk.CodeInvalidRequest, "YouTube Music Cookie格式错误")
	}
	if err := c.KVSet("cookie", []byte(cookies.credential())); err != nil {
		return errors.New("YouTube Music凭据保存失败")
	}
	return c.KVDelete("expired")
}

// 访客也能搜索，只有服务端的登录标志能确认Cookie状态。
func (p *provider) Status(c *pluginsdk.Context) (pluginsdk.AuthStatus, error) {
	snapshot, err := p.cookieSnapshot()
	if err != nil || len(snapshot.cookies) == 0 {
		return pluginsdk.AuthStatus{}, err
	}
	verified, active, err := p.checkCookie(snapshot.cookies)
	if err != nil {
		return pluginsdk.AuthStatus{}, err
	}
	if !active {
		return pluginsdk.AuthStatus{}, snapshot.expire(c)
	}
	return pluginsdk.AuthStatus{Authenticated: len(verified) != 0}, snapshot.renew(c, verified)
}

func (p *provider) checkCookie(cookies cookieSet) (cookieSet, bool, error) {
	var result loginResponse
	rotation, err := p.musicRequest("search", map[string]any{"query": "test", "params": songsFilter}, "", cookies, &result)
	if err != nil {
		if e, ok := errors.AsType[*pluginsdk.Error](err); ok && e.Code == pluginsdk.CodeAuthRequired {
			return nil, false, nil
		}
		return nil, false, err
	}
	active, known := result.authenticated()
	if !known || result.Error != nil {
		return nil, false, errors.New("YouTube Music未返回登录状态")
	}
	if !active {
		return nil, false, nil
	}
	return p.refreshSession(cookies.merge(rotation, time.Now())), true, nil
}

type loginResponse struct {
	Error           *struct{}
	ResponseContext struct {
		ServiceTrackingParams     []struct{ Params []struct{ Key, Value string } }
		MainAppWebResponseContext struct{ LoggedOut *bool }
	}
}

func (r *loginResponse) authenticated() (active, known bool) {
	if loggedOut := r.ResponseContext.MainAppWebResponseContext.LoggedOut; loggedOut != nil {
		return !*loggedOut, true
	}
	for _, service := range r.ResponseContext.ServiceTrackingParams {
		for _, param := range service.Params {
			if param.Key == "logged_in" && (param.Value == "0" || param.Value == "1") {
				return param.Value == "1", true
			}
		}
	}
	return false, false
}

// 音乐站首页会轮换API响应中未下发的会话字段。仅在登录检查成功后访问。
func (p *provider) refreshSession(cookies cookieSet) cookieSet {
	root := cookies.forPath("/")
	if !slices.ContainsFunc(root, func(c cookiePair) bool { return c.Name == "LOGIN_INFO" }) {
		return cookies
	}
	req, _ := http.NewRequest(http.MethodGet, origin+"/", nil)
	req.Header.Set("Cookie", root.header())
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := p.client.Do(req)
	if err != nil {
		return cookies
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return cookies
	}
	rotation := resp.Cookies()
	for _, c := range rotation {
		if c.Path == "" {
			c.Path = "/"
		}
	}
	return cookies.merge(rotation, time.Now())
}

func (r *loginResponse) canRenew() bool {
	active, known := r.authenticated()
	return r.Error == nil && (!known || active)
}

func (r *playerInfo) canRenew() bool {
	return r.PlayabilityStatus.Status == "OK" && r.loginResponse.canRenew()
}
