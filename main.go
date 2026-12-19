package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk"
)

const pluginVersion = "1.1.1"
const providerName = "youtubemusic"
const displayName = "YouTube Music"
const origin = "https://music.youtube.com"

var errInsufficientScope = pluginsdk.Fail(pluginsdk.CodeAuthRequired, "YouTube Music授权范围不足")

var commitSHA, buildTime, updateURL, versionURL string

type provider struct {
	client *http.Client
	cookie string
	oauth  bool
}

func init() {
	p := &provider{}
	pluginsdk.Register(pluginsdk.Plugin{
		Manifest: pluginsdk.Manifest{
			YouTubeOAuth: true,
			Name:         providerName, DisplayName: displayName, Code: "ytm",
			Version: pluginVersion, Commit: commitSHA, BuildTime: buildTime,
			UpdateURL: updateURL, VersionURL: versionURL,
			Commands:         []pluginsdk.Command{{Name: "ytmusic", Description: "使用YouTube Music点歌"}},
			LinkHosts:        []string{"youtube.com", "youtu.be"},
			HTTPAllowedHosts: []string{"music.youtube.com"},
			DefaultTagFormat: pluginsdk.TagFormatID3,
			ConfigSchema: []pluginsdk.ConfigField{
				{Key: "cookie", Type: "string", Secret: true, Default: "", Comment: "YouTube Music Cookie，未启用OAuth且留空时使用访客模式"},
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
	p.client = pluginsdk.NewHTTPClient()
	p.client.Timeout = time.Duration(cfg.Timeout) * time.Second
	p.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	p.oauth = credential == oauthCredential
	p.cookie = ""
	if p.oauth {
		return nil
	}
	if credential == "" {
		credential = cfg.Cookie
	}
	if credential == "" {
		saved, _, err := c.KVGet("cookie")
		if err != nil {
			return err
		}
		credential = string(saved)
	}
	p.cookie = cleanCookie(credential)
	if p.cookie != "" && !validCookieHeader(p.cookie) {
		return pluginsdk.Fail(pluginsdk.CodeInvalidRequest, "YouTube Music Cookie格式错误")
	}
	return nil
}

func (p *provider) post(endpoint string, payload map[string]any, result any) error {
	payload["context"] = map[string]any{"client": map[string]string{
		"clientName": "WEB_REMIX", "clientVersion": "1.20261213.16.00", "hl": "en", "gl": "US",
	}}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, origin+"/youtubei/v1/"+endpoint+"?prettyPrint=false", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	if p.oauth {
		req.Header.Set("Authorization", "Tuneweave YouTube")
	} else if p.cookie != "" {
		req.Header.Set("Cookie", p.cookie)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("YouTube Music %s请求失败", endpoint)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		code := pluginsdk.CodeInternal
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			if p.oauth && resp.StatusCode == http.StatusForbidden && insufficientScope(resp.Body) {
				return errInsufficientScope
			}
			code = pluginsdk.CodeAuthRequired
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

func insufficientScope(body io.Reader) bool {
	var result struct {
		Error struct{ Details []struct{ Reason string } }
	}
	if json.NewDecoder(body).Decode(&result) != nil {
		return false
	}
	for _, detail := range result.Error.Details {
		if detail.Reason == "ACCESS_TOKEN_SCOPE_INSUFFICIENT" {
			return true
		}
	}
	return false
}
