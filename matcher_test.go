package main

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk"
	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk/plugintest"
)

func TestManifestAndMatch(t *testing.T) {
	h := plugintest.New(t)
	var manifest pluginsdk.Manifest
	call(t, h, "manifest", nil, &manifest)
	if manifest.Name != "youtubemusic" || manifest.Code != "ytm" || len(manifest.Commands) != 1 || manifest.Commands[0].Name != "ytmusic" || manifest.AuthRequired {
		t.Fatalf("manifest %+v", manifest)
	}
	if manifest.ConfigSchema[0].Key != "cookie" || !manifest.ConfigSchema[0].Secret {
		t.Fatal("Cookie must be secret")
	}
	call(t, h, "init", nil, nil)
	var status pluginsdk.AuthStatus
	call(t, h, "auth.status", nil, &status)
	if status.Authenticated {
		t.Fatal("unexpected guest login")
	}
	const id = "dQw4w9WgXcQ"
	for _, text := range []string{id, "ytm:" + id, "YouTube: " + id, "ytmusic:" + id, "ytmsc:" + id,
		"music.youtube.com/watch?v=" + id + "&list=RDABC", "https://m.youtube.com/watch?v=" + id,
		"https://www.youtube.com/shorts/" + id, "https://youtube.com/embed/" + id,
		"https://youtube.com/v/" + id, "yt: https://youtu.be/" + id + "?si=a",
		"分享（https://youtu.be/" + id + "）。",
	} {
		var out struct{ Ref *pluginsdk.Ref }
		call(t, h, "provider.match", map[string]string{"text": text}, &out)
		if out.Ref == nil || out.Ref.ID != id || out.Ref.Provider != "youtubemusic" || out.Ref.ShareText != "https://music.youtube.com/watch?v="+id {
			t.Errorf("match %q = %+v", text, out.Ref)
		}
	}
	// 带前缀时单词形态的ID仍按视频ID处理
	var prefixed struct{ Ref *pluginsdk.Ref }
	call(t, h, "provider.match", map[string]string{"text": "ytm:Radioactive"}, &prefixed)
	if prefixed.Ref == nil || prefixed.Ref.ID != "Radioactive" {
		t.Errorf("prefixed id = %+v", prefixed.Ref)
	}
	for _, text := range []string{"hello world", "Radioactive", "unstoppable", "DAYDREAMING", "other:" + id, "https://youtu.be/short", "https://youtu.be.example.org/" + id, "https://fake@youtube.com/watch?v=" + id, "https://music.youtube.com/playlist?list=PLabcdefghijk"} {
		var out struct{ Ref *pluginsdk.Ref }
		call(t, h, "provider.match", map[string]string{"text": text}, &out)
		if out.Ref != nil {
			t.Errorf("unexpected match %q", text)
		}
	}
}

func TestAutomaticYouTubeLinks(t *testing.T) {
	h := plugintest.New(t)
	h.Config = map[string]string{"cookie": "SID=test"}
	p := new(provider)
	if err := p.initPlugin(&pluginsdk.Context{}, ""); err != nil {
		t.Fatal(err)
	}
	const id = "dQw4w9WgXcQ"
	const music = "https://music.youtube.com/watch?v=" + id
	const video = "https://youtu.be/1AEValEpikg"
	for _, tc := range []struct {
		text, responseID, category, want string
	}{
		{music, "", "", id},
		{video + " " + music, "", "", id},
		{video, "1AEValEpikg", "Comedy", ""},
		{"https://www.youtube.com/watch?v=BK1s5oPJ7B8", "BK1s5oPJ7B8", "People & Blogs", ""},
		{"https://youtube.com/shorts/1AEValEpikg", "1AEValEpikg", "", ""},
		{video, id, "Music", ""},
		{"https://www.youtube.com/watch?v=" + id, id, "Music", id},
		{"https://youtu.be/" + id, id, "Music", id},
	} {
		calls := 0
		h.Transport = transport(func(req *http.Request) (*http.Response, error) {
			calls++
			if req.URL.Host != "www.youtube.com" || req.URL.Path != "/youtubei/v1/player" || req.Header.Get("Cookie") != "" || req.Header.Get("Authorization") != "" || req.Header.Get("X-Origin") != "" {
				t.Fatal("expected anonymous public player")
			}
			var body struct {
				VideoID string
				Context struct{ Client struct{ HL string } }
			}
			if json.NewDecoder(req.Body).Decode(&body) != nil || body.Context.Client.HL != "en" || body.VideoID == "" {
				t.Fatal("invalid category request")
			}
			return reply(`{"videoDetails":{"videoId":"` + tc.responseID + `"},"microformat":{"playerMicroformatRenderer":{"category":"` + tc.category + `"}}}`)
		})
		ref, err := p.MatchAutomatic(nil, tc.text)
		if err != nil || (ref != nil) != (tc.want != "") || ref != nil && ref.ID != tc.want {
			t.Errorf("automatic match for %s = %v, %v", tc.text, ref, err)
		}
		if calls > 1 || (calls == 0) != (tc.responseID == "") {
			t.Fatalf("unexpected category requests: %d", calls)
		}
	}
	h.Transport = nil
	if ref, err := p.Match(nil, video); err != nil || ref == nil || ref.ID != "1AEValEpikg" {
		t.Fatal("manual YouTube match failed")
	}
	if ref, err := p.MatchAutomatic(nil, video); ref != nil || err == nil {
		t.Fatal("automatic match without category")
	}
}
