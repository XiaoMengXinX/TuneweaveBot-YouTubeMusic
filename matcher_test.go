package main

import (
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
	for _, text := range []string{"hello world", "other:" + id, "https://youtu.be/short", "https://youtu.be.example.org/" + id, "https://fake@youtube.com/watch?v=" + id, "https://music.youtube.com/playlist?list=PLabcdefghijk"} {
		var out struct{ Ref *pluginsdk.Ref }
		call(t, h, "provider.match", map[string]string{"text": text}, &out)
		if out.Ref != nil {
			t.Errorf("unexpected match %q", text)
		}
	}
}
