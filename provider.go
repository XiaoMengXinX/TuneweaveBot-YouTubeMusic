package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk"
)

type playerInfo struct {
	loginResponse
	PlayabilityStatus struct {
		Status, Reason string
		ErrorScreen    struct {
			PlayerErrorMessageRenderer struct {
				ProceedButton struct {
					ButtonRenderer struct {
						Command struct {
							SignalAction struct{ Signal string }
						}
					}
				}
			}
		}
	}
	VideoDetails struct {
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

func (result *playerInfo) logStatus(c *pluginsdk.Context, id, client string) {
	if status := result.PlayabilityStatus; status.Status != "OK" && status.Status != "" {
		c.Log(pluginsdk.LevelDebug, strings.TrimSpace(fmt.Sprintf("歌曲 %s %s 播放状态 %s %s", id, client, status.Status, status.Reason)))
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

// 队列不可用时可沿用播放器信息。限流和认证失败时停止请求。
func (p *provider) queueMetadata(ref pluginsdk.Ref) (pluginsdk.TrackSummary, error) {
	song, _, err := p.queue(ref)
	if e, ok := errors.AsType[*pluginsdk.Error](err); ok && (e.Code == pluginsdk.CodeRateLimited || e.Code == pluginsdk.CodeAuthRequired) {
		return song, err
	}
	return song, nil
}

func (p *provider) Metadata(_ *pluginsdk.Context, ref pluginsdk.Ref) (*pluginsdk.TrackSummary, error) {
	if err := validateRef(ref); err != nil {
		return nil, err
	}
	song, err := p.queueMetadata(ref)
	if err != nil {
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

func textLanguage(text string) string {
	var hangul, han, english, other bool
	for _, r := range text {
		switch {
		case unicode.In(r, unicode.Hiragana, unicode.Katakana):
			return "ja"
		case unicode.Is(unicode.Hangul, r):
			hangul = true
		case unicode.Is(unicode.Han, r):
			han = true
		case 'A' <= r && r <= 'Z' || 'a' <= r && r <= 'z':
			english = true
		case unicode.IsLetter(r):
			other = true
		}
	}
	switch {
	case hangul:
		return "ko"
	case han:
		return "zh-CN"
	case english && !other:
		return "en"
	}
	return ""
}

func (p *provider) playbackLanguage(song pluginsdk.TrackSummary) string {
	if p.fixedLanguage != "" {
		return p.fixedLanguage
	}
	locale := textLanguage(song.Title)
	// 汉字歌名本身无法区分中日韩，参考艺人署名中的假名和韩文。
	if locale == "zh-CN" {
		if artist := textLanguage(strings.Join(song.Artists, " ")); artist == "ja" || artist == "ko" {
			return artist
		}
	}
	return cmp.Or(locale, defaultLanguage)
}

func (p *provider) Resolve(c *pluginsdk.Context, ref pluginsdk.Ref) (*pluginsdk.Track, error) {
	if err := validateRef(ref); err != nil {
		return nil, err
	}
	song, err := p.queueMetadata(ref)
	if err != nil {
		return nil, err
	}
	locale := p.playbackLanguage(song)
	result := new(playerResponse)
	if err := p.postLocale("player", map[string]any{"videoId": ref.ID}, locale, result); err != nil {
		return nil, err
	}
	id := result.VideoDetails.VideoID
	fallback := result.reloadRequested() && (id == "" || id == ref.ID)
	if !fallback {
		if result.PlayabilityStatus.Status == "OK" && strings.TrimSpace(result.VideoDetails.Title) == "" {
			result.VideoDetails.Title = song.Title
		}
		if err := result.validate(ref); err != nil {
			result.logStatus(c, ref.ID, "WEB_REMIX")
			return nil, err
		}
	}

	play := &playback{
		track: pluginsdk.Track{Ref: songRef(ref.ID), ProviderName: displayName},
		solver: sync.OnceValues(func() (*jsSolver, error) {
			solver, err := p.loadJSSolver(c)
			if err != nil {
				c.Log(pluginsdk.LevelDebug, fmt.Sprintf("歌曲 %s 加载播放器脚本失败：%v", ref.ID, err))
			}
			return solver, err
		}),
		ctx: c,
	}
	play.track.URL = ref.URL
	if parts := strings.SplitN(ref.ResolveData, ":", 4); len(parts) == 4 && parts[0] == ref.ID {
		play.failedClient, play.failedFormat, play.failedURLHash = parts[1], parts[2], parts[3]
	}
	if id == ref.ID {
		play.fillMetadata(&result.playerInfo)
	}
	if fallback || (!play.tryAudio("WEB_REMIX", result) && play.probeFailed) {
		p.publicPlayer(play, locale)
		if play.track.AudioURL == "" && len(play.deferred) > 0 {
			play.tryCandidates(play.failedClient, play.deferred)
		}
	}
	track := &play.track
	if p.fixedLanguage != "" || locale == defaultLanguage {
		track.Title = cmp.Or(song.Title, track.Title)
	} else {
		track.Title = cmp.Or(track.Title, song.Title)
	}
	if len(song.Artists) > 0 {
		track.Artists = song.Artists
	}
	track.Album = song.Album
	track.DurationMS = cmp.Or(track.DurationMS, song.DurationMS)
	return play.result()
}

type playback struct {
	track  pluginsdk.Track
	solver func() (*jsSolver, error)
	ctx    *pluginsdk.Context
	denied map[string]bool

	failedClient, failedFormat, failedURLHash string
	deferred                                  []audioCandidate

	pluginErr                 error
	requestErr                error
	probeFailed               bool
	probeReason, decodeReason string
	restriction, formatReason string
}

// 播放器切换和下一轮探测都可能产生新的网络请求。使用本次 Resolve 的截止时间。
func (play *playback) canContinue() bool {
	host, ok := any(play.ctx).(interface{ Remaining() (time.Duration, bool) })
	if !ok {
		return true
	}
	if left, timed := host.Remaining(); timed && left < time.Second {
		if play.pluginErr == nil {
			play.pluginErr = cmp.Or(play.requestErr, errors.New("播放器请求剩余时间不足"))
		}
		return false
	}
	return true
}

func (play *playback) fillMetadata(info *playerInfo) {
	song := info.summary()
	track := &play.track
	track.Title = cmp.Or(track.Title, song.Title)
	if len(track.Artists) == 0 {
		track.Artists = song.Artists
	}
	track.DurationMS = cmp.Or(track.DurationMS, song.DurationMS)
	if track.CoverURL == "" {
		area := 0
		for _, thumb := range info.VideoDetails.Thumbnail.Thumbnails {
			if a := thumb.Width * thumb.Height; a >= area && strings.HasPrefix(thumb.URL, "https://") {
				track.CoverURL, area = thumb.URL, a
			}
		}
	}
}

func (play *playback) result() (*pluginsdk.Track, error) {
	track := &play.track
	if track.AudioURL == "" && play.pluginErr != nil {
		return nil, play.pluginErr
	}
	if track.Title == "" {
		if play.restriction != "" && track.AudioURL == "" {
			return track, &pluginsdk.NoAudio{Reason: cmp.Or(play.probeReason, play.decodeReason, play.restriction)}
		}
		if play.requestErr != nil {
			return nil, play.requestErr
		}
		return nil, pluginsdk.Fail(pluginsdk.CodeNotFound, "YouTube Music未返回该歌曲的元数据")
	}
	track.PageURL, track.ShareText = track.Ref.PageURL, track.Ref.ShareText
	track.TagFormat = pluginsdk.TagFormatID3
	track.TagPayload = pluginsdk.Tags{Title: track.Title, Artists: track.Artists, Album: track.Album}
	if track.AudioURL != "" {
		return track, nil
	}
	reason := cmp.Or(play.probeReason, play.decodeReason, play.restriction, play.formatReason)
	if reason == "" && play.requestErr != nil {
		play.ctx.Log(pluginsdk.LevelDebug, fmt.Sprintf("歌曲 %s 播放器请求未完成：%v", track.ID, play.requestErr))
		reason = "YouTube公开播放器请求失败"
	}
	return track, &pluginsdk.NoAudio{Reason: cmp.Or(reason, "YouTube Music要求重新加载播放页面，未提供音频直链")}
}

type audioCandidate struct {
	format          *audioFormat
	ext             string
	bitrate         int
	trackPreference int
}

type audioDecodeError struct {
	reason string
}

func (e *audioDecodeError) Error() string { return e.reason }

func (play *playback) audioFailure(err error, reason *string) {
	if e, ok := errors.AsType[*audioDecodeError](err); ok {
		*reason = cmp.Or(*reason, e.reason)
		return
	}
	if e, ok := errors.AsType[*pluginsdk.Error](play.pluginErr); !ok || e.Code != pluginsdk.CodeRateLimited {
		play.pluginErr = err
	}
}

func (play *playback) rejectPrevious() {
	play.probeFailed = true
	play.probeReason = "YouTube音频服务器拒绝访问"
}

func (play *playback) tryAudio(client string, r *playerResponse) bool {
	if reason := r.restriction(); reason != "" {
		r.logStatus(play.ctx, play.track.ID, client)
		play.restriction = cmp.Or(play.restriction, reason)
		return false
	}
	candidates, reason := r.audioCandidates()
	play.formatReason = cmp.Or(play.formatReason, reason)
	// 同一客户端的其他格式留到最后，先尝试其他客户端。
	if client == play.failedClient {
		play.deferred = candidates
		play.rejectPrevious()
		return false
	}
	return play.tryCandidates(client, candidates)
}

func (play *playback) tryCandidates(client string, candidates []audioCandidate) bool {
	for i, candidate := range candidates {
		format := strconv.Itoa(candidate.format.Itag)
		if candidate.format.Itag == 0 {
			format = candidate.ext + "-" + strconv.Itoa(candidate.bitrate)
		}
		format += "/" + url.QueryEscape(candidate.format.AudioTrack.ID)
		if client == play.failedClient && format == play.failedFormat {
			continue
		}
		if (i > 0 || play.probeFailed) && !play.canContinue() {
			return false
		}
		finalURL, err := play.decodeAudioCandidate(candidate.format)
		if err != nil {
			play.audioFailure(err, &play.decodeReason)
			continue
		}
		if play.denied[finalURL] {
			continue
		}
		urlHash := fmt.Sprintf("%x", sha256.Sum256([]byte(finalURL)))
		if urlHash == play.failedURLHash {
			play.rejectPrevious()
			continue
		}
		if err := play.probeAudio(finalURL, candidate.ext); err != nil {
			play.ctx.Log(pluginsdk.LevelDebug, fmt.Sprintf("歌曲 %s %s %s 探测未通过：%v", play.track.ID, client, candidate.ext, err))
			play.probeFailed = true
			play.audioFailure(err, &play.probeReason)
			continue
		}
		track := &play.track
		if play.ctx.CanProbeMedia && (play.probeFailed || play.failedClient != "") {
			play.ctx.Log(pluginsdk.LevelDebug, fmt.Sprintf("歌曲 %s %s %s 探测通过", track.ID, client, candidate.ext))
		}
		track.AudioURL = finalURL
		track.Extra = map[string]string{"retry_resolve_data": track.ID + ":" + client + ":" + format + ":" + urlHash}
		track.Ext = candidate.ext
		track.BitRate = candidate.bitrate
		track.Size, _ = strconv.ParseInt(candidate.format.ContentLength, 10, 64)
		return true
	}
	return false
}

func (r *playerResponse) restriction() string {
	switch r.PlayabilityStatus.Status {
	case "AGE_CHECK_REQUIRED", "AGE_VERIFICATION_REQUIRED":
		return "YouTube要求验证账号年龄"
	case "LOGIN_REQUIRED", "CONTENT_CHECK_REQUIRED":
		return "YouTube要求登录或验证后才能播放"
	}
	if len(r.StreamingData.LicenseInfos) > 0 {
		return "YouTube Music要求播放许可"
	}
	if r.PlayabilityStatus.Status != "OK" {
		reason := r.PlayabilityStatus.Reason
		if strings.Contains(reason, "not available in your country") ||
			strings.Contains(reason, "所在的国家/地区") || strings.Contains(reason, "所在的國家/地區") {
			return "当前地区无法播放这首歌"
		}
		return "YouTube Music当前不允许播放这首歌"
	}
	return ""
}

func (r *playerResponse) audioCandidates() ([]audioCandidate, string) {
	var candidates []audioCandidate
	sawAudio := false
	sawProtected := false
	for _, group := range [][]audioFormat{r.StreamingData.AdaptiveFormats, r.StreamingData.Formats} {
		for i := range group {
			f := &group[i]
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
			hasURL := f.URL != ""
			hasCipher := f.SignatureCipher != "" || f.Cipher != ""
			if hasURL == hasCipher {
				continue
			}
			bitrate := cmp.Or(f.AverageBitrate, f.Bitrate)
			candidates = append(candidates, audioCandidate{format: f, ext: ext, bitrate: bitrate, trackPreference: f.trackPreference()})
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
		if order := cmp.Compare(b.trackPreference, a.trackPreference); order != 0 {
			return order
		}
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
	if u == nil || u.Scheme != "https" || u.User != nil || u.Host != u.Hostname() || u.Path == "" || u.Path == "/" || u.Fragment != "" {
		return false
	}
	const suffix = ".googlevideo.com"
	host := strings.ToLower(u.Hostname())
	return len(host) > len(suffix) && strings.HasSuffix(host, suffix) && host[0] != '.'
}

func requestInterrupted(err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}

func solverLoadError(err error) error {
	if requestInterrupted(err) {
		return err
	}
	if pluginErr, ok := errors.AsType[*pluginsdk.Error](err); ok {
		return pluginErr
	}
	return &audioDecodeError{reason: "无法获取或解析YouTube Music播放器脚本"}
}

func (play *playback) decodeAudioCandidate(f *audioFormat) (string, error) {
	var encrypted, signatureParam string
	rawURL := f.URL
	if rawURL == "" {
		values, err := url.ParseQuery(cmp.Or(f.SignatureCipher, f.Cipher))
		if err != nil {
			return "", &audioDecodeError{reason: "YouTube Music音频签名格式无效"}
		}
		rawURL = values.Get("url")
		encrypted = values.Get("s")
		if rawURL == "" || encrypted == "" {
			return "", &audioDecodeError{reason: "YouTube Music音频签名信息不完整"}
		}
		signatureParam = cmp.Or(values.Get("sp"), "signature")
		if signatureParam == "s" || signatureParam == "n" {
			return "", &audioDecodeError{reason: "YouTube Music音频签名参数无效"}
		}
	}
	u, err := url.Parse(rawURL)
	if err != nil || !validAudioURL(u) {
		return "", &audioDecodeError{reason: "YouTube Music音频地址无效"}
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return "", &audioDecodeError{reason: "YouTube Music音频地址无效"}
	}
	if query.Has("s") {
		return "", &audioDecodeError{reason: "YouTube Music音频仍受签名保护"}
	}
	challenge := query.Get("n")
	if encrypted == "" && challenge == "" {
		return u.String(), nil
	}
	solver, err := play.solver()
	if err != nil {
		return "", solverLoadError(err)
	}
	if encrypted != "" {
		signature, err := solver.Signature(encrypted)
		if err != nil {
			return "", &audioDecodeError{reason: "无法解析YouTube Music音频签名"}
		}
		query.Set(signatureParam, signature)
	}
	if challenge != "" {
		solved, err := solver.N(challenge)
		if err != nil {
			return "", &audioDecodeError{reason: "无法解析YouTube Music音频参数"}
		}
		query.Set("n", solved)
	}
	u.RawQuery = query.Encode()
	return u.String(), nil
}

type audioFormat struct {
	Itag                                           int
	URL, MimeType, ContentLength                   string
	AverageBitrate, Bitrate                        int
	Cipher, SignatureCipher, DrmFamily, LicenseURL string
	DrmFamilies                                    []string
	IsEncrypted, IsDRM                             bool
	AudioTrack                                     struct {
		ID, DisplayName string
		AudioIsDefault  bool
	}
}

func (f *audioFormat) trackPreference() int {
	name := strings.ToLower(f.AudioTrack.DisplayName)
	switch {
	case strings.Contains(name, "descriptive"):
		return -1
	// 多语言播放器会把配音标为默认。原始音轨的ID以.4结尾，显示名称随hl变化。
	case strings.HasSuffix(f.AudioTrack.ID, ".4") || strings.Contains(name, "original"):
		return 2
	case f.AudioTrack.AudioIsDefault:
		return 1
	default:
		return 0
	}
}

func (f *audioFormat) protected() bool {
	return f.DrmFamily != "" || len(f.DrmFamilies) > 0 || f.LicenseURL != "" || f.IsEncrypted || f.IsDRM
}

func (f *audioFormat) audioExt() string {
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
