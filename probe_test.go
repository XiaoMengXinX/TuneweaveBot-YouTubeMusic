package main

import (
	"net/http"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk"
	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk/plugintest"
)

func TestProbeChecksDeclaredFormat(t *testing.T) {
	for _, tc := range []struct{ ext, header string }{
		{"m4a", "\x00\x00\x00\x18ftypdash"}, {"webm", "\x1a\x45\xdf\xa3\x42\x82\x84webm"}, {"mp3", "ID3"}, {"mp3", "\xff\xfb"},
	} {
		if !matchesAudioHeader(tc.ext, []byte(tc.header)) || matchesAudioHeader(tc.ext, []byte("<!DOCTYPE html>")) {
			t.Errorf("bad format check for %s", tc.ext)
		}
	}
}

func TestProbeRejectsOtherContainers(t *testing.T) {
	for ext, header := range map[string]string{"m4a": "0000ftypavif", "webm": "\x1a\x45\xdf\xa3\x42\x82\x88matroska", "mp3": "\xff\xeb"} {
		if matchesAudioHeader(ext, []byte(header)) {
			t.Errorf("accepted invalid %s", ext)
		}
	}
}

func TestProbeFallsBackFromMusicToPublic(t *testing.T) {
	h := plugintest.New(t)
	call(t, h, "init", nil, nil)
	h.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodGet {
			return reply("")
		}
		if req.URL.Host == "music.youtube.com" {
			return reply(strings.Replace(playable, "/audio", "/denied", 1))
		}
		return reply(playable)
	})
	for _, status := range []int{http.StatusForbidden, http.StatusTooManyRequests} {
		h.ProbeMedia = func(raw string) (pluginsdk.MediaProbe, error) {
			if strings.HasSuffix(raw, "/denied") {
				return pluginsdk.MediaProbe{Status: status}, nil
			}
			return pluginsdk.MediaProbe{Status: 206, Prefix: []byte("0000ftypdash")}, nil
		}
		var out resolved
		call(t, h, "provider.resolve", input, &out)
		if out.NoAudio != nil || out.Track == nil || !strings.HasSuffix(out.Track.AudioURL, "/audio") {
			t.Fatal("did not recover from a rejected media response")
		}
	}
}

func TestProbeSkipsWrongContainer(t *testing.T) {
	h := fakeAPI(t, func(string, map[string]any) string {
		return strings.Replace(playable, `"adaptiveFormats":[`, `"adaptiveFormats":[{"mimeType":"audio/mp4","bitrate":256000,"url":"https://r.googlevideo.com/wrong"},`, 1)
	})
	n := 0
	h.ProbeMedia = func(raw string) (pluginsdk.MediaProbe, error) {
		n++
		prefix := []byte("0000ftypdash")
		if strings.HasSuffix(raw, "/wrong") {
			prefix = []byte("ID3")
		}
		return pluginsdk.MediaProbe{Status: 200, Prefix: prefix}, nil
	}
	var out resolved
	call(t, h, "provider.resolve", input, &out)
	if n != 2 || out.Track == nil || !strings.HasSuffix(out.Track.AudioURL, "/audio") {
		t.Fatal("wrong container passed probe")
	}
	var detail string
	for _, entry := range h.Logs {
		if entry.Level == pluginsdk.LevelDebug {
			detail += entry.Message
		}
	}
	if !strings.Contains(detail, "探测未通过") || !strings.Contains(detail, "探测通过") || strings.Contains(detail, "googlevideo.com") {
		t.Fatalf("probe diagnostics: %s", detail)
	}
}

func TestProbeReusesDenialWithinResolve(t *testing.T) {
	h := plugintest.New(t)
	call(t, h, "init", nil, nil)
	h.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodGet {
			return reply("ytInitialPlayerResponse=" + playable)
		}
		return reply(playable)
	})
	probes := 0
	h.ProbeMedia = func(string) (pluginsdk.MediaProbe, error) { probes++; return pluginsdk.MediaProbe{Status: 403}, nil }
	for i := 1; i <= 2; i++ {
		var out resolved
		call(t, h, "provider.resolve", input, &out)
		if out.NoAudio == nil || probes != i || !strings.Contains(out.NoAudio.Reason, "拒绝访问") {
			t.Fatal("unexpected denial or probe count")
		}
	}
}

func TestDownloadRetryCandidates(t *testing.T) {
	const primary = "https://r.googlevideo.com/main"
	const backup = "https://r.googlevideo.com/backup"
	const other = "https://r.googlevideo.com/other"
	const formats = `{"playabilityStatus":{"status":"OK"},` + playerDetails + `,"streamingData":{"adaptiveFormats":[
		{"itag":140,"audioTrack":{"id":"en-US.4","displayName":"英语 (US)原始"},"mimeType":"audio/mp4","url":"` + primary + `","bitrate":128000},
		{"itag":140,"audioTrack":{"id":"zh-Hans.3","audioIsDefault":true},"mimeType":"audio/mp4","url":"` + backup + `","bitrate":128000}]}}`

	for _, tc := range []struct {
		name             string
		music, alternate bool
		want             string
	}{
		{"music to public", true, true, other},
		{"public to another client", false, true, other},
		{"other clients unavailable", false, false, backup},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := plugintest.New(t)
			call(t, h, "init", nil, nil)
			response := formats
			h.Transport = transport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Host == "music.youtube.com" {
					if req.URL.Path == "/youtubei/v1/next" {
						return reply(localizedQueue)
					}
					if tc.music {
						return reply(response)
					}
					return reply(reload)
				}
				if req.Method == http.MethodGet {
					return reply("")
				}
				switch req.Header.Get("X-YouTube-Client-Name") {
				case "7":
					if !tc.music && strings.Contains(req.Header.Get("User-Agent"), "Tizen") {
						return reply(response)
					}
				case "101":
					// 不同客户端可能返回同一条已被拒绝的直链。
					return reply(strings.Replace(playable, "https://r.googlevideo.com/audio", primary, 1))
				case "3":
					if tc.alternate {
						return reply(strings.Replace(playable, "https://r.googlevideo.com/audio", other, 1))
					}
				}
				return reply(reload)
			})
			var probes []string
			h.ProbeMedia = func(raw string) (pluginsdk.MediaProbe, error) {
				probes = append(probes, raw)
				return pluginsdk.MediaProbe{Status: 206, Prefix: []byte("0000ftypdash")}, nil
			}
			resolve := func(data, want string) string {
				t.Helper()
				probes = nil
				var out resolved
				ref := pluginsdk.Ref{ID: songID, ResolveData: data}
				call(t, h, "provider.resolve", map[string]any{"ref": ref}, &out)
				if out.Track == nil || out.Track.AudioURL != want || len(probes) != 1 || probes[0] != want {
					t.Fatal("unexpected audio selection or repeated media probe")
				}
				if out.Track.Title != "原名 - Song" || out.Track.Album != "专辑" {
					t.Fatal("lost queue metadata while selecting audio")
				}
				return out.Track.Extra["retry_resolve_data"]
			}
			data := resolve("", primary)
			if data == "" || strings.Contains(data, "googlevideo") {
				t.Fatal("expected an opaque retry hint")
			}
			response = strings.Replace(formats, primary, primary+"?renewed=1", 1)
			resolve(data, tc.want)
			resolve("", primary+"?renewed=1")
			resolve(strings.Replace(data, songID, "lmnopqrstuv", 1), primary+"?renewed=1")
		})
	}
}
