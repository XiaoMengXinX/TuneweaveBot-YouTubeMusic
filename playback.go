package main

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"

	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk"
)

func (r *playerResponse) reloadRequested() bool {
	status := r.PlayabilityStatus
	if status.Status != "UNPLAYABLE" || len(r.StreamingData.LicenseInfos) != 0 {
		return false
	}
	signal := status.ErrorScreen.PlayerErrorMessageRenderer.ProceedButton.ButtonRenderer.Command.SignalAction.Signal
	return signal == "RELOAD_PAGE" || status.Reason == "The page needs to be reloaded."
}

const watchOrigin = "https://www.youtube.com"

type publicClient struct {
	Number            string `json:"-"`
	Name              string `json:"clientName"`
	Version           string `json:"clientVersion"`
	UserAgent         string `json:"userAgent,omitempty"`
	DeviceMake        string `json:"deviceMake,omitempty"`
	DeviceModel       string `json:"deviceModel,omitempty"`
	OSName            string `json:"osName,omitempty"`
	OSVersion         string `json:"osVersion,omitempty"`
	AndroidSDKVersion int    `json:"androidSdkVersion,omitempty"`
	Language          string `json:"hl"`
}

var publicPlayerClients = []publicClient{
	{
		Number: "7", Name: "TVHTML5", Version: "5.20260707", DeviceMake: "Samsung", DeviceModel: "UKS9800",
		UserAgent: "Mozilla/5.0 (SMART-TV; Linux; Tizen 2.4.0) AppleWebKit/538.1 (KHTML, like Gecko) Version/2.4.0 TV Safari/538.1",
		OSName:    "Tizen", OSVersion: "2.4.0",
	},
	{
		Number: "101", Name: "VISIONOS", Version: "1.02", DeviceMake: "Apple", DeviceModel: "RealityDevice17,1",
		UserAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 15_7_3) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 Safari/605.1.15",
		OSName:    "visionOS", OSVersion: "26.5.23O471",
	},
	{
		Number: "3", Name: "ANDROID", Version: "21.26.364", AndroidSDKVersion: 30,
		UserAgent: "com.google.android.youtube/21.26.364 (Linux; U; Android 11) gzip",
		OSName:    "Android", OSVersion: "11",
	},
	{
		Number: "5", Name: "IOS", Version: "21.26.4", DeviceMake: "Apple", DeviceModel: "iPhone16,2",
		UserAgent: "com.google.ios.youtube/21.26.4 (iPhone16,2; U; CPU iOS 18_3_2 like Mac OS X;)",
		OSName:    "iPhone", OSVersion: "18.3.2.22D82",
	},
	{
		Number: "7", Name: "TVHTML5", Version: "5.20260707",
		UserAgent: "Mozilla/5.0 (ChromiumStylePlatform) Cobalt/Version",
	},
	{Number: "1", Name: "WEB", Version: "2.20260708.00.00"},
}

var publicPageConfig = regexp.MustCompile(`"(INNERTUBE_API_KEY|VISITOR_DATA)"\s*:\s*"((?:\\.|[^"\\])*)"`)

type publicPageInfo struct {
	apiKey      string
	visitorData string
	player      *playerResponse
}

func parsePublicPage(body []byte) publicPageInfo {
	var info publicPageInfo
	for _, match := range publicPageConfig.FindAllSubmatch(body, -1) {
		value, err := strconv.Unquote(`"` + string(match[2]) + `"`)
		if err != nil {
			continue
		}
		switch string(match[1]) {
		case "INNERTUBE_API_KEY":
			info.apiKey = cmp.Or(info.apiKey, value)
		case "VISITOR_DATA":
			info.visitorData = cmp.Or(info.visitorData, value)
		}
	}
	info.player = initialPlayer(bytes.NewReader(body))
	return info
}

func (p *provider) publicRequest(req *http.Request) (io.ReadCloser, error) {
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, requestError("公开播放器请求失败", err)
	}
	if resp.StatusCode == http.StatusOK {
		return resp.Body, nil
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusTooManyRequests:
		return nil, pluginsdk.Fail(pluginsdk.CodeRateLimited, "YouTube公开播放器限流")
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, pluginsdk.Fail(pluginsdk.CodeAuthRequired, "YouTube公开播放器拒绝访问")
	case http.StatusNotFound:
		return nil, pluginsdk.Fail(pluginsdk.CodeNotFound, "YouTube公开播放器未找到该歌曲")
	default:
		return nil, pluginsdk.Fail(pluginsdk.CodeInternal, fmt.Sprintf("公开播放器请求失败（HTTP %d）", resp.StatusCode))
	}
}

func (p *provider) publicPage(id, locale string) (publicPageInfo, error) {
	req, err := http.NewRequest(http.MethodGet, watchOrigin+"/watch?v="+url.QueryEscape(id)+"&hl="+url.QueryEscape(locale), nil)
	if err != nil {
		return publicPageInfo{}, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := p.publicRequest(req)
	if err != nil {
		return publicPageInfo{}, err
	}
	defer resp.Close()
	body, err := io.ReadAll(resp)
	if err != nil {
		return publicPageInfo{}, fmt.Errorf("播放页读取失败：%w", err)
	}
	return parsePublicPage(body), nil
}

func (p *provider) publicPlayerRequest(id string, client publicClient, page publicPageInfo, result *playerResponse) error {
	payload := map[string]any{
		"videoId": id,
		"playbackContext": map[string]any{
			"contentPlaybackContext": map[string]any{"html5Preference": "HTML5_PREF_WANTS"},
		},
		"context": map[string]any{"client": client},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	endpoint := watchOrigin + "/youtubei/v1/player?prettyPrint=false"
	if page.apiKey != "" {
		endpoint += "&key=" + url.QueryEscape(page.apiKey)
	}
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", watchOrigin)
	req.Header.Set("X-YouTube-Client-Name", client.Number)
	req.Header.Set("X-YouTube-Client-Version", client.Version)
	req.Header.Set("User-Agent", cmp.Or(client.UserAgent, "Mozilla/5.0"))
	if page.visitorData != "" {
		req.Header.Set("X-Goog-Visitor-Id", page.visitorData)
	}
	resp, err := p.publicRequest(req)
	if err != nil {
		return err
	}
	defer resp.Close()
	if err := json.NewDecoder(resp).Decode(result); err != nil {
		return fmt.Errorf("解析公开播放器响应失败：%w", err)
	}
	if result.PlayabilityStatus.Status == "" {
		return pluginsdk.Fail(pluginsdk.CodeInternal, "YouTube公开播放器响应格式异常")
	}
	return nil
}

func (play *playback) publicFailure(err error) {
	if requestInterrupted(err) {
		play.pluginErr = cmp.Or(play.pluginErr, err)
		return
	}
	if e, ok := errors.AsType[*pluginsdk.Error](err); ok {
		switch e.Code {
		case pluginsdk.CodeRateLimited:
			play.pluginErr = e
			return
		case pluginsdk.CodeAuthRequired:
			play.restriction = cmp.Or(play.restriction, "YouTube公开播放器拒绝访问")
			return
		}
	}
	play.requestErr = cmp.Or(play.requestErr, err)
}

func (p *provider) publicPlayer(play *playback, locale string) {
	if !play.canContinue() {
		return
	}
	id := play.track.ID
	page, pageErr := p.publicPage(id, locale)
	if pageErr != nil {
		play.publicFailure(pageErr)
	}
	for _, client := range publicPlayerClients {
		if !play.canContinue() {
			break
		}
		client.Language = locale
		var alt playerResponse
		if err := p.publicPlayerRequest(id, client, page, &alt); err != nil {
			play.publicFailure(err)
			continue
		}
		if play.tryPublic(client.Name+"/"+client.DeviceModel, &alt) {
			return
		}
	}
	if page.player != nil {
		play.tryPublic("watch", page.player)
	}
}

// 受限响应可能只给出原因。采用音频时必须有匹配的videoId。
func (play *playback) tryPublic(client string, r *playerResponse) bool {
	if id := r.VideoDetails.VideoID; id == play.track.ID {
		play.fillMetadata(&r.playerInfo)
	} else if id != "" || r.PlayabilityStatus.Status == "OK" {
		return false
	}
	if play.track.AudioURL == "" && !r.reloadRequested() {
		play.tryAudio(client, r)
	}
	return play.track.AudioURL != "" && play.track.Title != ""
}

// 只读到播放器JSON结束，跳过页面其余脚本和推荐列表。
func initialPlayer(body io.Reader) *playerResponse {
	in := bufio.NewReader(body)
	const suffix = "tInitialPlayerResponse"
	for {
		_, err := in.ReadSlice('y')
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			return nil
		}
		next, _ := in.Peek(len(suffix))
		if string(next) != suffix {
			continue
		}
		in.Discard(len(suffix))
		for {
			b, err := in.ReadByte()
			if err != nil {
				return nil
			}
			if b == '=' {
				var r playerResponse
				if json.NewDecoder(in).Decode(&r) != nil || r.PlayabilityStatus.Status == "" {
					return nil
				}
				return &r
			}
			if b != ' ' && b != '\t' && b != '\n' && b != '\r' {
				break
			}
		}
	}
}
