package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk"
	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk/plugintest"
)

const reload = `{"playabilityStatus":{"status":"UNPLAYABLE","reason":"The page needs to be reloaded."},` + playerDetails + `}`
const playable = `{"playabilityStatus":{"status":"OK"},` + playerDetails + `,"streamingData":{"adaptiveFormats":[{"mimeType":"audio/mp4","url":"https://r.googlevideo.com/audio"}]}}`

func TestPublicPlayback(t *testing.T) {
	page := strings.Repeat(" ", 4086) + "var ytInitialPlayerResponse = " + playable + ";</script>"
	for _, tc := range []struct {
		name, player, page, reason string
	}{
		{"direct", playable, "", ""},
		{"page", reload, page, ""},
		{"missing JSON", reload, "<html></html>", "重新加载"},
		{"wrong page", reload, strings.Replace(page, songID, "lmnopqrstuv", 1), "重新加载"},
		{"wrong player", strings.Replace(playable, songID, "lmnopqrstuv", 1), "", "重新加载"},
		{"no ID", strings.Replace(playable, songID, "", 1), "", "重新加载"},
		{"login", `{"playabilityStatus":{"status":"LOGIN_REQUIRED"}}`, "", "登录"},
		{"region", `{"playabilityStatus":{"status":"UNPLAYABLE","reason":"This video is not available in your country"}}`, "", "地区"},
		{"page age", reload, "ytInitialPlayerResponse=" + `{"playabilityStatus":{"status":"AGE_CHECK_REQUIRED"}}`, "年龄"},
		{"malformed", "not JSON", "", "请求失败"},
		{"age", `{"playabilityStatus":{"status":"AGE_VERIFICATION_REQUIRED"}}`, "", "年龄"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := plugintest.New(t)
			call(t, h, "init", map[string]string{"credential": "SAPISID=main"}, nil)
			var usedPage bool
			var publicClients []string
			h.Transport = transport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Host == "music.youtube.com" {
					if req.Header.Get("Cookie") == "" || req.Header.Get("Authorization") == "" {
						t.Fatal("missing music session")
					}
					return reply(reload)
				}
				if req.URL.Host != "www.youtube.com" || req.Header.Get("Cookie") != "" || req.Header.Get("Authorization") != "" || req.Header.Get("X-Origin") != "" {
					t.Fatal("unexpected public request or credentials")
				}
				if req.Method == "POST" && req.URL.Path == "/youtubei/v1/player" {
					var payload map[string]any
					if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
						t.Fatal(err)
					}
					context := payload["context"].(map[string]any)
					client := context["client"].(map[string]any)
					publicClients = append(publicClients, client["clientName"].(string))
					return reply(tc.player)
				}
				if req.Method != "GET" || req.URL.Path != "/watch" || req.URL.Query().Get("v") != songID {
					t.Fatal("unexpected watch request")
				}
				usedPage = true
				return reply(tc.page)
			})
			var out resolved
			call(t, h, "provider.resolve", input, &out)
			if (tc.name == "page" && !usedPage) || out.Track == nil || out.Track.ID != songID || out.Track.Title != "Song" {
				t.Fatalf("invalid metadata or page request: %+v", out)
			}
			if tc.name == "page" && !slices.Equal(publicClients, []string{"TVHTML5", "VISIONOS", "ANDROID", "IOS"}) {
				t.Fatalf("public clients = %v", publicClients)
			}
			if tc.reason == "" {
				if out.NoAudio != nil || out.Track.Ext != "m4a" || out.Track.AudioURL != "https://r.googlevideo.com/audio" {
					t.Fatal("missing public audio")
				}
			} else if out.Track.AudioURL != "" || out.NoAudio == nil || !strings.Contains(out.NoAudio.Reason, tc.reason) {
				t.Fatalf("unexpected restriction: %v", out.NoAudio)
			}
		})
	}
}

func TestPublicPlaybackCanRecoverMissingInitialDetails(t *testing.T) {
	h := plugintest.New(t)
	call(t, h, "init", map[string]string{"credential": "SAPISID=main"}, nil)
	h.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "music.youtube.com" {
			return reply(`{"playabilityStatus":{"status":"UNPLAYABLE","reason":"The page needs to be reloaded."}}`)
		}
		if req.Header.Get("Cookie") != "" || req.Header.Get("Authorization") != "" || req.Header.Get("X-Origin") != "" {
			t.Fatal("public fallback carried session credentials")
		}
		return reply(playable)
	})
	var out resolved
	call(t, h, "provider.resolve", input, &out)
	if out.NoAudio != nil || out.Track == nil || out.Track.Title != "Song" || out.Track.AudioURL != "https://r.googlevideo.com/audio" {
		t.Fatalf("fallback did not recover initial details: %+v", out)
	}
}

func TestPublicPlaybackSkipsOKWithoutAudio(t *testing.T) {
	h := plugintest.New(t)
	call(t, h, "init", nil, nil)
	var clients []string
	h.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "music.youtube.com" {
			return reply(reload)
		}
		if req.Method == http.MethodGet {
			return reply("")
		}
		var payload map[string]any
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		client := payload["context"].(map[string]any)["client"].(map[string]any)
		clients = append(clients, client["clientName"].(string))
		if len(clients) == 1 {
			return reply(`{"playabilityStatus":{"status":"OK"},` + playerDetails + `}`)
		}
		return reply(playable)
	})
	var out resolved
	call(t, h, "provider.resolve", input, &out)
	if !slices.Equal(clients, []string{"TVHTML5", "VISIONOS"}) || out.NoAudio != nil || out.Track.AudioURL == "" {
		t.Fatalf("public client fallback = %v, result = %+v", clients, out)
	}
}

func TestPublicPlayerUsesWebpageContext(t *testing.T) {
	h := plugintest.New(t)
	call(t, h, "init", nil, nil)
	page := `{"INNERTUBE_API_KEY":"public-key","VISITOR_DATA":"visitor-data"}`
	h.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "music.youtube.com" {
			return reply(reload)
		}
		if req.URL.Host != "www.youtube.com" || req.Header.Get("Cookie") != "" || req.Header.Get("Authorization") != "" || req.Header.Get("X-Origin") != "" {
			t.Fatal("public request carried credentials")
		}
		if req.Method == http.MethodGet {
			return reply(page)
		}
		if req.URL.Query().Get("key") != "public-key" || req.Header.Get("X-Goog-Visitor-Id") != "visitor-data" || req.Header.Get("X-YouTube-Client-Name") != "7" {
			t.Fatalf("missing public context: query=%v headers=%v", req.URL.Query(), req.Header)
		}
		if req.Header.Get("User-Agent") == "" || req.Header.Get("X-YouTube-Client-Version") == "" || req.Header.Get("Origin") != "https://www.youtube.com" {
			t.Fatal("missing public client headers")
		}
		var payload map[string]any
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if payload["contentCheckOk"] != true || payload["racyCheckOk"] != true || payload["playbackContext"] == nil {
			t.Fatal("missing playback context")
		}
		return reply(playable)
	})
	var out resolved
	call(t, h, "provider.resolve", input, &out)
	if out.NoAudio != nil || out.Track == nil || out.Track.AudioURL == "" {
		t.Fatalf("public context request did not resolve: %+v", out)
	}
}

func TestPlaybackRestrictions(t *testing.T) {
	h := fakeAPI(t, func(_ string, _ map[string]any) string {
		return strings.TrimSuffix(reload, "}") + `,"streamingData":{"licenseInfos":[{}]}}`
	})
	var out resolved
	call(t, h, "provider.resolve", input, &out)
	if out.NoAudio == nil || !strings.Contains(out.NoAudio.Reason, "许可") {
		t.Fatal("license restriction lost")
	}

	for _, status := range []int{403, 429, 500} {
		h.Transport = transport(func(req *http.Request) (*http.Response, error) {
			if req.URL.Host == "music.youtube.com" {
				return reply(reload)
			}
			if req.Method == http.MethodGet {
				return reply("")
			}
			if req.Method != "POST" {
				t.Fatal("unexpected retry")
			}
			return &http.Response{StatusCode: status}, nil
		})
		var result resolved
		err := h.Call("provider.resolve", input, nil, &result)
		if status == 429 {
			if e, ok := errors.AsType[*pluginsdk.Error](err); !ok || e.Code != pluginsdk.CodeRateLimited {
				t.Fatalf("lost rate limit: %v", err)
			}
		} else if err != nil || result.NoAudio == nil || result.Track == nil || result.Track.Title != "Song" {
			t.Fatal("public denial affected music login or metadata")
		}
	}
}

func TestAgeRestrictionKeepsSession(t *testing.T) {
	h := fakeAPI(t, func(_ string, _ map[string]any) string {
		return `{"playabilityStatus":{"status":"AGE_VERIFICATION_REQUIRED"}}`
	})
	err := h.Call("provider.resolve", input, nil, nil)
	if e, ok := errors.AsType[*pluginsdk.Error](err); !ok || e.Code != pluginsdk.CodeNotFound {
		t.Fatalf("unexpected age restriction: %v", err)
	}
}
