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
