package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"

	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk"
)

func (r *playerResponse) reloadRequested() bool {
	return r.PlayabilityStatus.Status == "UNPLAYABLE" && r.PlayabilityStatus.Reason == "The page needs to be reloaded."
}

const watchOrigin = "https://www.youtube.com"

var publicPlayerClients = []map[string]any{
	{
		"clientName": "TVHTML5", "clientVersion": "5.20260707", "deviceMake": "Samsung", "deviceModel": "UKS9800",
		"userAgent": "Mozilla/5.0 (SMART-TV; Linux; Tizen 2.4.0) AppleWebKit/538.1 (KHTML, like Gecko) Version/2.4.0 TV Safari/538.1",
		"osName":    "Tizen", "osVersion": "2.4.0", "hl": "en",
	},
	{
		"clientName": "VISIONOS", "clientVersion": "1.02", "deviceMake": "Apple", "deviceModel": "RealityDevice17,1",
		"userAgent": "Mozilla/5.0 (Macintosh; Intel Mac OS X 15_7_3) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 Safari/605.1.15",
		"osName":    "visionOS", "osVersion": "26.5.23O471", "hl": "en",
	},
	{
		"clientName": "ANDROID", "clientVersion": "21.26.364", "androidSdkVersion": 30,
		"userAgent": "com.google.android.youtube/21.26.364 (Linux; U; Android 11) gzip",
		"osName":    "Android", "osVersion": "11", "hl": "en",
	},
	{
		"clientName": "IOS", "clientVersion": "21.26.4", "deviceMake": "Apple", "deviceModel": "iPhone16,2",
		"userAgent": "com.google.ios.youtube/21.26.4 (iPhone16,2; U; CPU iOS 18_3_2 like Mac OS X;)",
		"osName":    "iPhone", "osVersion": "18.3.2.22D82", "hl": "en",
	},
}

var publicPageConfig = regexp.MustCompile(`"(?:INNERTUBE_API_KEY|VISITOR_DATA)"\s*:\s*"((?:\\.|[^"\\])*)"`)

type publicPageInfo struct {
	apiKey      string
	visitorData string
	player      *playerResponse
}

func parsePublicPage(body []byte) publicPageInfo {
	var info publicPageInfo
	for _, match := range publicPageConfig.FindAllSubmatch(body, -1) {
		value, err := strconv.Unquote(`"` + string(match[1]) + `"`)
		if err != nil {
			continue
		}
		if bytes.Contains(match[0], []byte("INNERTUBE_API_KEY")) && info.apiKey == "" {
			info.apiKey = value
		}
		if bytes.Contains(match[0], []byte("VISITOR_DATA")) && info.visitorData == "" {
			info.visitorData = value
		}
	}
	info.player = initialPlayer(bytes.NewReader(body))
	return info
}

func publicClientNumber(name string) string {
	switch name {
	case "TVHTML5":
		return "7"
	case "VISIONOS":
		return "101"
	case "ANDROID":
		return "3"
	case "IOS":
		return "5"
	default:
		return ""
	}
}

func (p *provider) publicPage(id string) (publicPageInfo, error) {
	req, err := http.NewRequest(http.MethodGet, watchOrigin+"/watch?v="+url.QueryEscape(id), nil)
	if err != nil {
		return publicPageInfo{}, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := p.client.Do(req)
	if err != nil {
		return publicPageInfo{}, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusTooManyRequests:
		return publicPageInfo{}, pluginsdk.Fail(pluginsdk.CodeRateLimited, "YouTube播放页限流")
	case http.StatusUnauthorized, http.StatusForbidden:
		return publicPageInfo{}, pluginsdk.Fail(pluginsdk.CodeAuthRequired, "YouTube播放页拒绝访问")
	case http.StatusOK:
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return publicPageInfo{}, err
		}
		return parsePublicPage(body), nil
	default:
		return publicPageInfo{}, pluginsdk.Fail(pluginsdk.CodeInternal, "YouTube播放页请求失败")
	}
}

func (p *provider) publicPlayerRequest(id string, client map[string]any, page publicPageInfo, result any) error {
	payload := map[string]any{
		"videoId": id,
		"playbackContext": map[string]any{
			"contentPlaybackContext": map[string]any{"html5Preference": "HTML5_PREF_WANTS"},
		},
		"contentCheckOk": true,
		"racyCheckOk":    true,
		"context":        map[string]any{"client": client},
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
	if name, ok := client["clientName"].(string); ok {
		if number := publicClientNumber(name); number != "" {
			req.Header.Set("X-YouTube-Client-Name", number)
		}
	}
	if version, ok := client["clientVersion"].(string); ok {
		req.Header.Set("X-YouTube-Client-Version", version)
	}
	if userAgent, ok := client["userAgent"].(string); ok && userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
	if page.visitorData != "" {
		req.Header.Set("X-Goog-Visitor-Id", page.visitorData)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return errors.New("YouTube公开播放器请求失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		code := pluginsdk.CodeInternal
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			code = pluginsdk.CodeAuthRequired
		case http.StatusTooManyRequests:
			code = pluginsdk.CodeRateLimited
		case http.StatusNotFound:
			code = pluginsdk.CodeNotFound
		}
		return pluginsdk.Fail(code, "YouTube公开播放器请求失败")
	}
	if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
		return errors.New("YouTube公开播放器响应格式异常")
	}
	return nil
}

// 公开播放器只接收videoId，独立于音乐站的登录会话。
func (p *provider) publicPlayer(id string) (*playerResponse, error) {
	page, pageErr := p.publicPage(id)
	var blocked *playerResponse
	reload := false
	rateLimited := false
	authDenied := false
	var requestErr error
	for _, client := range publicPlayerClients {
		var alt playerResponse
		err := p.publicPlayerRequest(id, client, page, &alt)
		if err != nil {
			if e, ok := errors.AsType[*pluginsdk.Error](err); ok {
				switch e.Code {
				case pluginsdk.CodeRateLimited:
					rateLimited = true
				case pluginsdk.CodeAuthRequired:
					authDenied = true
				}
				continue
			}
			if requestErr == nil {
				requestErr = err
			}
			continue
		}
		if alt.VideoDetails.VideoID != "" && alt.VideoDetails.VideoID != id {
			continue
		}
		if alt.PlayabilityStatus.Status == "OK" && alt.VideoDetails.VideoID == id {
			if candidates, _ := alt.audioCandidates(); len(candidates) > 0 {
				return &alt, nil
			}
			continue
		}
		if alt.reloadRequested() {
			reload = true
		}
		if blocked == nil && alt.PlayabilityStatus.Status != "" && alt.PlayabilityStatus.Status != "OK" {
			candidate := alt
			blocked = &candidate
		}
	}
	if !reload {
		if blocked != nil && blocked.PlayabilityStatus.Status != "OK" {
			return blocked, nil
		}
		if rateLimited {
			return nil, pluginsdk.Fail(pluginsdk.CodeRateLimited, "YouTube公开播放器限流")
		}
		if authDenied {
			return nil, pluginsdk.Fail(pluginsdk.CodeAuthRequired, "YouTube公开播放器拒绝访问")
		}
		if requestErr != nil {
			return nil, requestErr
		}
		return nil, nil
	}
	if page.player != nil && page.player.matches(id) {
		return page.player, nil
	}
	if pageErr != nil {
		if blocked != nil && blocked.PlayabilityStatus.Status != "OK" {
			return blocked, nil
		}
		return nil, pageErr
	}
	if blocked != nil && blocked.PlayabilityStatus.Status != "OK" {
		return blocked, nil
	}
	return nil, nil
}

// 受限响应可能只给出原因。采用音频时必须有匹配的videoId。
func (r *playerResponse) matches(id string) bool {
	if r.VideoDetails.VideoID != "" {
		return r.VideoDetails.VideoID == id
	}
	status := r.PlayabilityStatus.Status
	return status != "" && status != "OK"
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
				if json.NewDecoder(in).Decode(&r) != nil {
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
