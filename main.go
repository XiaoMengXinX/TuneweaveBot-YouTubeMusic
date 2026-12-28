package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk"
)

const pluginVersion = "1.6.5"
const providerName = "youtubemusic"
const displayName = "YouTube Music"
const defaultLanguage = "zh-CN"
const autoLanguage = "auto"
const origin = "https://music.youtube.com"

var commitSHA, buildTime, updateURL, versionURL string

type provider struct {
	host              *pluginsdk.Context
	client            *http.Client
	fixedLanguage     string
	initialCredential string
}

func init() {
	p := &provider{}
	pluginsdk.Register(pluginsdk.Plugin{
		Manifest: pluginsdk.Manifest{
			Name: providerName, DisplayName: displayName, Code: "ytm",
			Version: pluginVersion, Commit: commitSHA, BuildTime: buildTime,
			UpdateURL: updateURL, VersionURL: versionURL,
			Commands:         []pluginsdk.Command{{Name: "ytmusic", Description: "使用YouTube Music点歌"}},
			LinkHosts:        []string{"youtube.com", "youtu.be"},
			HTTPAllowedHosts: []string{"music.youtube.com", "www.youtube.com"},
			MediaProbeHosts:  []string{"*.googlevideo.com"},
			AuthNotify:       new(false),
			DefaultTagFormat: pluginsdk.TagFormatID3,
			ConfigSchema: []pluginsdk.ConfigField{
				{Key: "cookie", Type: "string", Secret: true, Default: "", Comment: "YouTube Music Cookie，留空使用访客模式"},
				{Key: "language", Type: "string", Default: autoLanguage, Comment: "auto按歌名选择播放器语言，也可指定zh-CN、zh-TW、ja、ko、en等"},
				{Key: "timeout", Type: "int", Default: 20, Comment: "单次YouTube Music API请求的超时秒数"},
			},
		},
		Init: p.initPlugin, Provider: p, Auth: p,
	})
}

func main() {}

func (p *provider) initPlugin(c *pluginsdk.Context, credential string) error {
	cfg := struct {
		Cookie   string
		Language string
		Timeout  int
	}{Timeout: 20}
	if err := c.Config(&cfg); err != nil {
		return err
	}
	if cfg.Timeout <= 0 {
		return pluginsdk.Fail(pluginsdk.CodeInvalidRequest, "timeout必须大于0")
	}
	p.host = c
	p.fixedLanguage = strings.TrimSpace(cfg.Language)
	if strings.EqualFold(p.fixedLanguage, autoLanguage) {
		p.fixedLanguage = ""
	}
	p.client = pluginsdk.NewHTTPClient()
	p.client.Timeout = time.Duration(cfg.Timeout) * time.Second
	p.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	p.initialCredential = ""
	_, found, err := c.KVGet("cookie")
	if err != nil || found {
		return err
	}
	if credential == "" {
		credential = cfg.Cookie
	}
	p.initialCredential = parseCookies(credential).credential()
	if credential != "" && p.initialCredential == "" {
		return pluginsdk.Fail(pluginsdk.CodeInvalidRequest, "YouTube Music Cookie格式错误")
	}
	return nil
}

type musicResponse interface{ canRenew() bool }

// 登录失败时的底层错误可能包含 Cookie 或 URL。
func requestError(action string, err error) error {
	host, _ := errors.AsType[*pluginsdk.Error](err)

	if sdk, ok := any(host).(interface{ LogCause() error }); ok && host != nil {
		if cause := sdk.LogCause(); cause != nil {
			return fmt.Errorf("%s：%w", action, cause)
		}
	}
	for _, cause := range []error{context.DeadlineExceeded, context.Canceled, io.EOF, io.ErrUnexpectedEOF} {
		if errors.Is(err, cause) || (host != nil && host.Message == cause.Error()) {
			return fmt.Errorf("%s：%w", action, cause)
		}
	}
	return errors.New(action)
}

func (p *provider) post(endpoint string, payload map[string]any, result musicResponse) error {
	return p.postLocale(endpoint, payload, "", result)
}

func (p *provider) postLocale(endpoint string, payload map[string]any, locale string, result musicResponse) error {
	snapshot, err := p.cookieSnapshot()
	if err != nil {
		return err
	}
	cookies := snapshot.cookies
	if snapshot.expired() {
		cookies = nil
	}
	rotation, err := p.musicRequest(endpoint, payload, locale, cookies, result)
	if err == nil && len(rotation) != 0 && result.canRenew() {
		if err := snapshot.renew(p.host, cookies.merge(rotation, time.Now())); err != nil && err != errSessionChanged {
			p.host.Log(pluginsdk.LevelWarn, requestError("保存更新后的会话失败", err).Error())
		}
	}
	return err
}

func (p *provider) musicRequest(endpoint string, payload map[string]any, locale string, cookies cookieSet, result any) ([]*http.Cookie, error) {
	return p.sendRequest(origin, endpoint, payload, map[string]any{
		"clientName": "WEB_REMIX", "clientVersion": "1.20261213.16.00", "hl": cmp.Or(locale, p.fixedLanguage, defaultLanguage), "gl": "US",
	}, cookies.forPath(musicAPIPath), result)
}

func (p *provider) sendRequest(base, endpoint string, payload map[string]any, client map[string]any, cookies cookieSet, result any) ([]*http.Cookie, error) {
	payload["context"] = map[string]any{"client": client}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, base+musicAPIPath+endpoint+"?prettyPrint=false", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if base == origin {
		req.Header.Set("Origin", origin)
		if len(cookies) != 0 {
			req.Header.Set("Cookie", cookies.header())
			if auth := cookies.authorization(time.Now()); auth != "" {
				req.Header.Set("Authorization", auth)
				req.Header.Set("X-Origin", origin)
			}
		}
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, requestError(endpoint+" 请求失败", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		code := pluginsdk.CodeInternal
		switch resp.StatusCode {
		case http.StatusUnauthorized:
			code = pluginsdk.CodeAuthRequired
		case http.StatusForbidden:
			if base == watchOrigin {
				code = pluginsdk.CodeAuthRequired
			}
		case http.StatusTooManyRequests:
			code = pluginsdk.CodeRateLimited
		case http.StatusNotFound:
			code = pluginsdk.CodeNotFound
		}
		return nil, pluginsdk.Fail(code, fmt.Sprintf("YouTube Music %s HTTP %d", endpoint, resp.StatusCode))
	}
	var rotation []*http.Cookie
	if len(cookies) != 0 {
		rotation = resp.Cookies()
	}
	decoder := json.NewDecoder(resp.Body)
	if err := decoder.Decode(&result); err != nil {
		return nil, fmt.Errorf("解析 %s 响应失败：%w", endpoint, err)
	}
	if result == nil {
		return nil, fmt.Errorf("YouTube Music %s响应格式异常", endpoint)
	}
	if len(rotation) != 0 {
		if _, err := decoder.Token(); err != io.EOF {
			if err != nil {
				return nil, fmt.Errorf("读取 %s 响应失败：%w", endpoint, err)
			}
			return nil, fmt.Errorf("YouTube Music %s响应格式异常", endpoint)
		}
	}
	return rotation, nil
}
