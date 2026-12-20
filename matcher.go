package main

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk"
)

var videoID = regexp.MustCompile(`^[a-zA-Z0-9_-]{11}$`)

// plainWord 匹配全小写、全大写或首字母大写的纯字母串，随机视频ID几乎不会是这种形态。
var plainWord = regexp.MustCompile(`^(?:[A-Z]?[a-z]+|[A-Z]+)$`)
var shareLink = regexp.MustCompile(`(?i)https?://[^\s<>"'，。！？；、（）【】《》“”「」]+`)

func songRef(id string) pluginsdk.Ref {
	page := origin + "/watch?v=" + id
	return pluginsdk.Ref{Provider: providerName, ID: id, PageURL: page, ShareText: page}
}

func (*provider) Match(_ *pluginsdk.Context, text string) (*pluginsdk.Ref, error) {
	ref, _ := matchLink(text, false)
	return ref, nil
}

func (p *provider) MatchAutomatic(_ *pluginsdk.Context, text string) (*pluginsdk.Ref, error) {
	ref, checkCategory := matchLink(text, true)
	if !checkCategory {
		return ref, nil
	}
	var result struct {
		VideoDetails struct{ VideoID string }
		Microformat  struct {
			PlayerMicroformatRenderer struct{ Category string }
		}
	}
	if err := p.webPlayer(ref.ID, &result); err != nil {
		return nil, err
	}
	if result.VideoDetails.VideoID != ref.ID || result.Microformat.PlayerMicroformatRenderer.Category != "Music" {
		return nil, nil
	}
	return ref, nil
}

func matchLink(text string, automatic bool) (*pluginsdk.Ref, bool) {
	text = strings.TrimSpace(text)
	bare := true
	if prefix, value, ok := strings.Cut(text, ":"); ok {
		switch strings.ToLower(strings.TrimSpace(prefix)) {
		case "ytm", "ytmusic", "youtubemusic", "yt", "youtube", "ytmsc":
			text = strings.TrimSpace(value)
			bare = false
		}
	}
	// 不带前缀的11位单词（如 Radioactive）是搜索词，交给搜索处理。
	if videoID.MatchString(text) && !(bare && plainWord.MatchString(text)) {
		ref := songRef(text)
		return &ref, false
	}
	if !strings.Contains(text, "/") {
		return nil, false
	}
	links := shareLink.FindAllString(text, -1)
	if len(links) == 0 {
		links = []string{"https://" + text}
	}
	var video *pluginsdk.Ref
	for _, raw := range links {
		u, err := url.Parse(strings.TrimRight(raw, ".,!?;)]}"))
		if err != nil || u.User != nil {
			continue
		}
		if id := linkID(u); videoID.MatchString(id) {
			ref := songRef(id)
			if !automatic || strings.EqualFold(u.Hostname(), "music.youtube.com") {
				return &ref, false
			}
			if video == nil {
				video = &ref
			}
		}
	}
	return video, video != nil
}

func linkID(u *url.URL) string {
	path := strings.Trim(u.Path, "/")
	first, rest, _ := strings.Cut(path, "/")
	switch strings.ToLower(u.Hostname()) {
	case "youtu.be", "www.youtu.be":
		return first
	case "youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com":
		switch first {
		case "watch":
			return u.Query().Get("v")
		case "shorts", "embed", "v":
			id, _, _ := strings.Cut(rest, "/")
			return id
		}
	}
	return ""
}

func validateRef(ref pluginsdk.Ref) error {
	if ref.Sub != "" {
		return pluginsdk.Fail(pluginsdk.CodeUnsupported, "仅支持YouTube Music单曲")
	}
	if !videoID.MatchString(ref.ID) {
		return pluginsdk.Fail(pluginsdk.CodeInvalidRequest, "无效的YouTube videoId")
	}
	return nil
}
