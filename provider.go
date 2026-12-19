package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"mime"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk"
)

type playerInfo struct {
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
}

type playerResponse struct {
	playerInfo
	StreamingData struct {
		AdaptiveFormats, Formats []audioFormat
		LicenseInfos             []json.RawMessage
	}
}

func (result *playerInfo) validate(ref pluginsdk.Ref) error {
	details := result.VideoDetails
	if details.VideoID != ref.ID || strings.TrimSpace(details.Title) == "" {
		if result.PlayabilityStatus.Status == "LOGIN_REQUIRED" {
			return pluginsdk.Fail(pluginsdk.CodeAuthRequired, "YouTube Music要求登录或验证")
		}
		return pluginsdk.Fail(pluginsdk.CodeNotFound, "YouTube Music未返回该歌曲的元数据")
	}
	return nil
}

func (r *playerInfo) summary() pluginsdk.TrackSummary {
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
		return p.playerMetadata(ref, "")
	}
	if len(song.Artists) == 0 || song.DurationMS == 0 {
		if meta, err := p.playerMetadata(ref, ""); err == nil {
			if len(song.Artists) == 0 {
				song.Artists = meta.Artists
			}
			song.DurationMS = cmp.Or(song.DurationMS, meta.DurationMS)
		}
	}
	return &song, nil
}

func (p *provider) Recording(_ *pluginsdk.Context, ref pluginsdk.Ref, locale string) (*pluginsdk.TrackSummary, error) {
	if err := validateRef(ref); err != nil {
		return nil, err
	}
	return p.playerMetadata(ref, locale)
}

func (p *provider) playerMetadata(ref pluginsdk.Ref, locale string) (*pluginsdk.TrackSummary, error) {
	var result playerInfo
	if err := p.postLocale("player", map[string]any{"videoId": ref.ID}, locale, &result); err != nil {
		return nil, err
	}
	if err := result.validate(ref); err != nil {
		return nil, err
	}
	song := result.summary()
	return &song, nil
}

func (p *provider) Resolve(c *pluginsdk.Context, ref pluginsdk.Ref) (*pluginsdk.Track, error) {
	if err := validateRef(ref); err != nil {
		return nil, err
	}
	result := new(playerResponse)
	if err := p.post("player", map[string]any{"videoId": ref.ID}, result); err != nil {
		return nil, err
	}
	canFallback := result.reloadRequested() && len(result.StreamingData.LicenseInfos) == 0
	if result.VideoDetails.VideoID != "" && result.VideoDetails.VideoID != ref.ID {
		return nil, result.validate(ref)
	}
	if !canFallback {
		if err := result.validate(ref); err != nil {
			return nil, err
		}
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
	if canFallback {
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
			if track.Title == "" && result.VideoDetails.VideoID == ref.ID {
				song = result.summary()
				track.Title, track.Artists, track.DurationMS = song.Title, song.Artists, song.DurationMS
			}
		}
	}
	reason, err := p.audio(c, result, track)
	if err != nil {
		return nil, err
	}
	if reason != "" {
		return track, &pluginsdk.NoAudio{Reason: reason}
	}
	return track, nil
}

type audioCandidate struct {
	format  audioFormat
	ext     string
	bitrate int
}

type audioDecodeError struct {
	reason string
}

func (e *audioDecodeError) Error() string { return e.reason }

type solverLoader struct {
	provider *provider
	ctx      *pluginsdk.Context
	tried    bool
	solver   *jsSolver
	err      error
}

func (l *solverLoader) get() (*jsSolver, error) {
	if !l.tried {
		l.tried = true
		l.solver, l.err = l.provider.loadJSSolver(l.ctx)
	}
	return l.solver, l.err
}

func (p *provider) audio(c *pluginsdk.Context, r *playerResponse, track *pluginsdk.Track) (string, error) {
	switch status := r.PlayabilityStatus; {
	case status.Status == "AGE_CHECK_REQUIRED" || status.Status == "AGE_VERIFICATION_REQUIRED":
		return "YouTube要求验证账号年龄", nil
	case status.Status == "LOGIN_REQUIRED" || status.Status == "CONTENT_CHECK_REQUIRED":
		return "YouTube要求登录或验证后才能播放", nil
	case len(r.StreamingData.LicenseInfos) > 0:
		return "YouTube Music要求播放许可", nil
	case r.reloadRequested():
		return "YouTube Music要求重新加载播放页面，未提供音频直链", nil
	case status.Status != "OK":
		if strings.Contains(status.Reason, "not available in your country") {
			return "当前地区无法播放这首歌", nil
		}
		return "YouTube Music当前不允许播放这首歌", nil
	}
	candidates, reason := r.audioCandidates()
	if len(candidates) == 0 {
		return reason, nil
	}
	loader := &solverLoader{provider: p, ctx: c}
	var formatReason string
	var pluginErr error
	for _, candidate := range candidates {
		finalURL, err := p.decodeAudioCandidate(candidate, loader)
		if err != nil {
			if err, ok := errors.AsType[*pluginsdk.Error](err); ok {
				if pluginErr == nil {
					pluginErr = err
				}
				continue
			}
			if decodeErr, ok := errors.AsType[*audioDecodeError](err); ok {
				if formatReason == "" {
					formatReason = decodeErr.reason
				}
				continue
			}
			return "", err
		}
		track.AudioURL = finalURL
		track.Ext = candidate.ext
		track.BitRate = candidate.bitrate
		track.Size, _ = strconv.ParseInt(candidate.format.ContentLength, 10, 64)
		return "", nil
	}
	if pluginErr != nil {
		return "", pluginErr
	}
	if formatReason == "" {
		formatReason = "YouTube Music未提供可直接下载的未加密音频"
	}
	return formatReason, nil
}

func (r *playerResponse) audioCandidates() ([]audioCandidate, string) {
	var candidates []audioCandidate
	sawAudio := false
	sawProtected := false
	for _, group := range [][]audioFormat{r.StreamingData.AdaptiveFormats, r.StreamingData.Formats} {
		for _, f := range group {
			if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(f.MimeType)), "audio/") {
				continue
			}
			sawAudio = true
			if f.protected() {
				sawProtected = true
				continue
			}
			ext := f.audioExt()
			if ext == "" {
				continue
			}
			if f.URL != "" {
				if f.Cipher != "" || f.SignatureCipher != "" {
					continue
				}
			} else if f.SignatureCipher == "" && f.Cipher == "" {
				continue
			}
			bitrate := cmp.Or(f.AverageBitrate, f.Bitrate)
			candidates = append(candidates, audioCandidate{format: f, ext: ext, bitrate: bitrate})
		}
	}
	if len(candidates) == 0 {
		if sawProtected {
			return nil, "YouTube Music音频受DRM或其他播放保护限制"
		}
		if sawAudio {
			return nil, "YouTube Music未提供受支持的音频格式"
		}
		return nil, "YouTube Music未提供音频格式"
	}
	slices.SortStableFunc(candidates, func(a, b audioCandidate) int {
		if (a.ext == "m4a") != (b.ext == "m4a") {
			if a.ext == "m4a" {
				return -1
			}
			return 1
		}
		return cmp.Compare(b.bitrate, a.bitrate)
	})
	return candidates, ""
}

func validAudioURL(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || !strings.EqualFold(u.Host, u.Hostname()) {
		return false
	}
	const suffix = ".googlevideo.com"
	host := strings.ToLower(u.Hostname())
	return len(host) > len(suffix) && strings.HasSuffix(host, suffix) && host[0] != '.'
}

func solverLoadError(err error) error {
	if pluginErr, ok := errors.AsType[*pluginsdk.Error](err); ok {
		return pluginErr
	}
	return &audioDecodeError{reason: "无法获取或解析YouTube Music播放器脚本"}
}

func (p *provider) decodeAudioCandidate(candidate audioCandidate, loader *solverLoader) (string, error) {
	f := candidate.format
	var rawURL, encrypted, signatureParam string
	hasCipher := false
	if f.URL != "" {
		rawURL = f.URL
	} else {
		cipherText := f.SignatureCipher
		if cipherText == "" {
			cipherText = f.Cipher
		}
		values, err := url.ParseQuery(cipherText)
		if err != nil {
			return "", &audioDecodeError{reason: "YouTube Music音频签名格式无效"}
		}
		rawURL = values.Get("url")
		encrypted = values.Get("s")
		signatureParam = values.Get("sp")
		if rawURL == "" || encrypted == "" {
			return "", &audioDecodeError{reason: "YouTube Music音频签名信息不完整"}
		}
		hasCipher = true
	}
	u, err := url.Parse(rawURL)
	if err != nil || !validAudioURL(u) {
		return "", &audioDecodeError{reason: "YouTube Music音频地址无效"}
	}
	query := u.Query()
	if query.Has("s") {
		return "", &audioDecodeError{reason: "YouTube Music音频仍受签名保护"}
	}
	challenge := query.Get("n")
	rewriteQuery := false
	if hasCipher {
		if signatureParam == "" {
			signatureParam = "signature"
		}
		if signatureParam == "s" || signatureParam == "n" {
			return "", &audioDecodeError{reason: "YouTube Music音频签名参数无效"}
		}
		solver, err := loader.get()
		if err != nil {
			return "", solverLoadError(err)
		}
		signature, err := solver.Signature(encrypted)
		if err != nil {
			return "", &audioDecodeError{reason: "无法解析YouTube Music音频签名"}
		}
		query.Set(signatureParam, signature)
		rewriteQuery = true
	}
	if challenge != "" {
		solver, err := loader.get()
		if err != nil {
			return "", solverLoadError(err)
		}
		solved, err := solver.N(challenge)
		if err != nil {
			return "", &audioDecodeError{reason: "无法解析YouTube Music音频参数"}
		}
		query.Set("n", solved)
		rewriteQuery = true
	}
	if rewriteQuery {
		u.RawQuery = query.Encode()
	}
	if !validAudioURL(u) || u.Query().Has("s") {
		return "", &audioDecodeError{reason: "YouTube Music音频地址无效"}
	}
	return u.String(), nil
}

type audioFormat struct {
	URL, MimeType, ContentLength                   string
	AverageBitrate, Bitrate                        int
	Cipher, SignatureCipher, DrmFamily, LicenseURL string
	DrmFamilies                                    []string
	IsEncrypted, IsDRM                             bool
}

func (f audioFormat) protected() bool {
	return f.DrmFamily != "" || len(f.DrmFamilies) > 0 || f.LicenseURL != "" || f.IsEncrypted || f.IsDRM
}

func (f audioFormat) audioExt() string {
	if f.protected() {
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
