package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"mime"
	"net/url"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk"
)

type playerResponse struct {
	PlayabilityStatus struct{ Status, Reason string }
	VideoDetails      struct {
		VideoID, Title, Author, LengthSeconds string
		Thumbnail                             struct {
			Thumbnails []struct {
				URL           string
				Width, Height int
			}
		}
	}
	StreamingData struct {
		AdaptiveFormats, Formats []audioFormat
		LicenseInfos             []json.RawMessage
	}
}

func (p *provider) player(ref pluginsdk.Ref) (*playerResponse, error) {
	var result playerResponse
	if err := p.post("player", map[string]any{"videoId": ref.ID}, &result); err != nil {
		return nil, err
	}
	details := result.VideoDetails
	if details.VideoID != ref.ID || strings.TrimSpace(details.Title) == "" {
		if result.PlayabilityStatus.Status == "LOGIN_REQUIRED" {
			return nil, pluginsdk.Fail(pluginsdk.CodeAuthRequired, "YouTube Music要求登录或验证")
		}
		return nil, pluginsdk.Fail(pluginsdk.CodeNotFound, "YouTube Music未返回该歌曲的元数据")
	}
	return &result, nil
}

func (r *playerResponse) summary() pluginsdk.TrackSummary {
	d := r.VideoDetails
	seconds, _ := strconv.Atoi(d.LengthSeconds)
	song := pluginsdk.TrackSummary{Ref: songRef(d.VideoID), Title: strings.TrimSpace(d.Title), DurationMS: seconds * 1000}
	if author := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(d.Author), " - Topic")); author != "" {
		song.Artists = []string{author}
	}
	return song
}

func (p *provider) Metadata(_ *pluginsdk.Context, ref pluginsdk.Ref) (*pluginsdk.TrackSummary, error) {
	if err := validateRef(ref); err != nil {
		return nil, err
	}
	song, _, err := p.queue(ref)
	if e, ok := errors.AsType[*pluginsdk.Error](err); ok && (e.Code == pluginsdk.CodeRateLimited || e.Code == pluginsdk.CodeAuthRequired) {
		return nil, err
	}
	if song.Title == "" {
		return p.playerMetadata(ref)
	}
	if len(song.Artists) == 0 || song.DurationMS == 0 {
		if meta, err := p.playerMetadata(ref); err == nil {
			if len(song.Artists) == 0 {
				song.Artists = meta.Artists
			}
			song.DurationMS = cmp.Or(song.DurationMS, meta.DurationMS)
		}
	}
	return &song, nil
}

func (p *provider) playerMetadata(ref pluginsdk.Ref) (*pluginsdk.TrackSummary, error) {
	result, err := p.player(ref)
	if err != nil {
		return nil, err
	}
	song := result.summary()
	return &song, nil
}

func (p *provider) Resolve(_ *pluginsdk.Context, ref pluginsdk.Ref) (*pluginsdk.Track, error) {
	if err := validateRef(ref); err != nil {
		return nil, err
	}
	result, err := p.player(ref)
	if err != nil {
		return nil, err
	}
	song := result.summary()
	track := &pluginsdk.Track{
		Ref: song.Ref, Title: song.Title, Artists: song.Artists, DurationMS: song.DurationMS,
		ProviderName: displayName, PageURL: song.PageURL, ShareText: song.ShareText,
		TagFormat: pluginsdk.TagFormatID3, TagPayload: pluginsdk.Tags{Title: song.Title, Artists: song.Artists},
	}
	track.URL = ref.URL
	area := 0
	for _, thumb := range result.VideoDetails.Thumbnail.Thumbnails {
		if a := thumb.Width * thumb.Height; a >= area && strings.HasPrefix(thumb.URL, "https://") {
			track.CoverURL = thumb.URL
			area = a
		}
	}
	if result.reloadRequested() && len(result.StreamingData.LicenseInfos) == 0 {
		alt, err := p.publicPlayer(ref.ID)
		if err != nil {
			if e, ok := errors.AsType[*pluginsdk.Error](err); ok {
				switch e.Code {
				case pluginsdk.CodeRateLimited:
					return nil, err
				case pluginsdk.CodeAuthRequired:
					return track, &pluginsdk.NoAudio{Reason: "YouTube公开播放器拒绝访问"}
				}
			}
			return track, &pluginsdk.NoAudio{Reason: "YouTube公开播放器请求失败"}
		}
		if alt != nil {
			result = alt
		}
	}
	if reason := result.audio(track); reason != "" {
		return track, &pluginsdk.NoAudio{Reason: reason}
	}
	return track, nil
}

func (r *playerResponse) audio(track *pluginsdk.Track) string {
	switch status := r.PlayabilityStatus; {
	case status.Status == "AGE_CHECK_REQUIRED" || status.Status == "AGE_VERIFICATION_REQUIRED":
		return "YouTube要求验证账号年龄"
	case status.Status == "LOGIN_REQUIRED" || status.Status == "CONTENT_CHECK_REQUIRED":
		return "YouTube要求登录或验证后才能播放"
	case len(r.StreamingData.LicenseInfos) > 0:
		return "YouTube Music要求播放许可"
	case r.reloadRequested():
		return "YouTube Music要求重新加载播放页面，未提供音频直链"
	case status.Status != "OK":
		if strings.Contains(status.Reason, "not available in your country") {
			return "当前地区无法播放这首歌"
		}
		return "YouTube Music当前不允许播放这首歌"
	}
	streams := r.StreamingData
	selectAudio(track, streams.AdaptiveFormats)
	selectAudio(track, streams.Formats)
	if track.AudioURL == "" {
		return "YouTube Music未提供可直接下载的未加密音频"
	}
	return ""
}

func selectAudio(track *pluginsdk.Track, formats []audioFormat) {
	for _, f := range formats {
		ext := f.directExt()
		if ext == "" {
			continue
		}
		bitrate := cmp.Or(f.AverageBitrate, f.Bitrate)
		if track.Ext == "m4a" && ext != "m4a" {
			continue
		}
		preferM4A := ext == "m4a" && track.Ext != "m4a"
		if track.AudioURL != "" && !preferM4A && bitrate <= track.BitRate {
			continue
		}
		track.AudioURL, track.Ext, track.BitRate = f.URL, ext, bitrate
		track.Size, _ = strconv.ParseInt(f.ContentLength, 10, 64)
	}
}

type audioFormat struct {
	URL, MimeType, ContentLength                   string
	AverageBitrate, Bitrate                        int
	Cipher, SignatureCipher, DrmFamily, LicenseURL string
	DrmFamilies                                    []string
	IsEncrypted, IsDRM                             bool
}

func (f audioFormat) directExt() string {
	if f.URL == "" || f.Cipher != "" || f.SignatureCipher != "" {
		return ""
	}
	if f.DrmFamily != "" || len(f.DrmFamilies) > 0 || f.LicenseURL != "" || f.IsEncrypted || f.IsDRM {
		return ""
	}
	u, err := url.Parse(f.URL)
	if err != nil || u.Scheme != "https" || u.User != nil || !strings.HasSuffix(strings.ToLower(u.Host), ".googlevideo.com") || u.Query().Has("s") {
		return ""
	}
	kind, params, err := mime.ParseMediaType(f.MimeType)
	if err != nil {
		return ""
	}
	switch kind {
	case "audio/mp4", "audio/x-m4a", "audio/m4a":
		if codec := params["codecs"]; codec == "" || strings.HasPrefix(codec, "mp4a") {
			return "m4a"
		}
	case "audio/webm":
		return "webm"
	case "audio/mpeg":
		return "mp3"
	}
	return ""
}
