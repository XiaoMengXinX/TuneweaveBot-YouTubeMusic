package main

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"

	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk"
)

func (r *playerResponse) reloadRequested() bool {
	return r.PlayabilityStatus.Status == "UNPLAYABLE" && r.PlayabilityStatus.Reason == "The page needs to be reloaded."
}

const watchOrigin = "https://www.youtube.com"

// 公开播放器只接收videoId，独立于音乐站的登录会话。
func (p *provider) publicPlayer(id string) (*playerResponse, error) {
	var alt playerResponse
	err := p.request(watchOrigin, "player", map[string]any{"videoId": id}, map[string]string{"clientName": "VISIONOS", "clientVersion": "1.02", "hl": "en"}, &alt)
	if err != nil {
		return nil, err
	}
	if !alt.matches(id) {
		return nil, nil
	}
	if !alt.reloadRequested() || len(alt.StreamingData.LicenseInfos) > 0 {
		return &alt, nil
	}
	resp, err := p.client.Get(watchOrigin + "/watch?v=" + id)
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
