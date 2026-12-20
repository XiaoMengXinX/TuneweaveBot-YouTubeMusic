package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk"
)

const pluginVersion = "1.4.4"
const providerName = "youtubemusic"
const displayName = "YouTube Music"
const origin = "https://music.youtube.com"

var commitSHA, buildTime, updateURL, versionURL string

type provider struct {
	host         *pluginsdk.Context
	client       *http.Client
	cookie       string
	allowRenewal bool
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
			DefaultTagFormat: pluginsdk.TagFormatID3,
			ConfigSchema: []pluginsdk.ConfigField{
				{Key: "cookie", Type: "string", Secret: true, Default: "", Comment: "YouTube Music Cookie，留空使用访客模式"},
				{Key: "timeout", Type: "int", Default: 20, Comment: "单次YouTube Music API请求的超时秒数"},
			},
		},
		Init: p.initPlugin, Provider: p, Auth: p,
	})
}

func main() {}

func (p *provider) initPlugin(c *pluginsdk.Context, credential string) error {
	cfg := struct {
		Cookie  string
		Timeout int
	}{Timeout: 20}
	if err := c.Config(&cfg); err != nil {
		return err
	}
	if cfg.Timeout <= 0 {
		return pluginsdk.Fail(pluginsdk.CodeInvalidRequest, "timeout必须大于0")
	}
	p.host = c
	p.allowRenewal = true
	p.client = pluginsdk.NewHTTPClient()
	p.client.Timeout = time.Duration(cfg.Timeout) * time.Second
	p.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	saved, found, err := c.KVGet("cookie")
	if err != nil {
		return err
	}
	if found {
		credential = string(saved)
	} else if credential == "" {
		credential = cfg.Cookie
	}
	p.cookie = cleanCookie(credential)
	if credential != "" && !validCookieHeader(p.cookie) {
		return pluginsdk.Fail(pluginsdk.CodeInvalidRequest, "YouTube Music Cookie格式错误")
	}
	return nil
}

func (p *provider) post(endpoint string, payload map[string]any, result any) error {
	return p.postLocale(endpoint, payload, "", result)
}

func (p provider) postLocale(endpoint string, payload map[string]any, locale string, result any) error {
	if p.allowRenewal {
		if err := p.syncCookieFromKV(); err != nil {
			return err
		}
	}
	if p.cookie != "" {
		expired, found, err := p.host.KVGet("expired")
		if err != nil {
			return err
		}
		if found {
			digest := sha256.Sum256([]byte(p.cookie))
			if bytes.Equal(expired, digest[:]) {
				p.cookie = ""
			}
		}
	}
	return p.musicRequest(endpoint, payload, locale, result)
}

func (p *provider) syncCookieFromKV() error {
	saved, found, err := p.host.KVGet("cookie")
	if err != nil {
		return err
	}
	if found {
		p.cookie = cleanCookie(string(saved))
	}
	return nil
}

func (p *provider) musicRequest(endpoint string, payload map[string]any, locale string, result any) error {
	if locale == "" {
		locale = "en"
	}
	return p.request(origin, endpoint, payload, map[string]any{
		"clientName": "WEB_REMIX", "clientVersion": "1.20261213.16.00", "hl": locale, "gl": "US",
	}, result)
}

func (p *provider) request(base, endpoint string, payload map[string]any, client map[string]any, result any) error {
	payload["context"] = map[string]any{"client": client}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, base+"/youtubei/v1/"+endpoint+"?prettyPrint=false", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if base == origin {
		req.Header.Set("Origin", origin)
		if p.cookie != "" {
			req.Header.Set("Cookie", p.cookie)
			if auth := cookieAuthorization(p.cookie, time.Now()); auth != "" {
				req.Header.Set("Authorization", auth)
				req.Header.Set("X-Origin", origin)
			}
		}
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("YouTube Music %s请求失败", endpoint)
	}
	defer resp.Body.Close()
	if base == origin && p.allowRenewal {
		p.mergeResponseCookies(req.URL.Path, resp)
	}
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
		return pluginsdk.Fail(code, fmt.Sprintf("YouTube Music %s HTTP %d", endpoint, resp.StatusCode))
	}
	if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
		return fmt.Errorf("YouTube Music %s响应格式异常", endpoint)
	}
	return nil
}
