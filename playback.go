package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"

	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk"
)

func (r *playerResponse) reloadRequested() bool {
	return r.PlayabilityStatus.Status == "UNPLAYABLE" && r.PlayabilityStatus.Reason == "The page needs to be reloaded."
}

const watchOrigin = "https://www.youtube.com"

var publicPlayerClients = []map[string]any{
	{"clientName": "VISIONOS", "clientVersion": "1.02", "hl": "en"},
	{"clientName": "ANDROID", "clientVersion": "20.10.38", "androidSdkVersion": 30, "hl": "en"},
	{"clientName": "IOS", "clientVersion": "20.10.4", "deviceModel": "iPhone14,5", "osName": "iOS", "osVersion": "17.5.1", "hl": "en"},
}

// 公开播放器只接收videoId，独立于音乐站的登录会话。
func (p *provider) publicPlayer(id string) (*playerResponse, error) {
	var blocked *playerResponse
	reload := false
	rateLimited := false
	authDenied := false
	var requestErr error
	for _, client := range publicPlayerClients {
		var alt playerResponse
		err := p.request(watchOrigin, "player", map[string]any{"videoId": id}, client, &alt)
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
	resp, err := p.client.Get(watchOrigin + "/watch?v=" + url.QueryEscape(id))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusTooManyRequests:
		return nil, pluginsdk.Fail(pluginsdk.CodeRateLimited, "YouTube播放页限流")
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, pluginsdk.Fail(pluginsdk.CodeAuthRequired, "YouTube播放页拒绝访问")
	case http.StatusOK:
		if page := initialPlayer(resp.Body); page != nil && page.matches(id) {
			return page, nil
		}
		if blocked != nil && blocked.PlayabilityStatus.Status != "OK" {
			return blocked, nil
		}
		return nil, nil
	default:
		return nil, pluginsdk.Fail(pluginsdk.CodeInternal, "YouTube播放页请求失败")
	}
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
