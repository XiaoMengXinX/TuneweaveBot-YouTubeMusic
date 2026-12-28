package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk"
	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk/plugintest"
)

const reload = `{"playabilityStatus":{"status":"UNPLAYABLE","reason":"The page needs to be reloaded."},` + playerDetails + `}`
const localizedReload = `{"playabilityStatus":{"status":"UNPLAYABLE","reason":"需要重新加载页面。",
	"errorScreen":{"playerErrorMessageRenderer":{"proceedButton":{"buttonRenderer":{"command":{"signalAction":{"signal":"RELOAD_PAGE"}}}}}}},` + playerDetails + `}`
const playable = `{"playabilityStatus":{"status":"OK"},` + playerDetails + `,"streamingData":{"adaptiveFormats":[{"mimeType":"audio/mp4","url":"https://r.googlevideo.com/audio"}]}}`

func TestPublicPlayback(t *testing.T) {
	page := strings.Repeat(" ", 4086) + "var ytInitialPlayerResponse = " + playable + ";</script>"
	for _, tc := range []struct {
		name, player, page, reason string
	}{
		{"direct", playable, "", ""},
		{"decode then page", strings.Replace(playable, "r.googlevideo.com", "example.org", 1), page, ""},
		{"decode failed", strings.Replace(playable, "r.googlevideo.com", "example.org", 1), "", "地址无效"},
		{"unsupported", strings.Replace(playable, "audio/mp4", "audio/unknown", 1), "", "受支持"},
		{"DRM", strings.Replace(playable, `"mimeType"`, `"isDRM":true,"mimeType"`, 1), "", "DRM"},
		{"license", strings.Replace(playable, `"adaptiveFormats"`, `"licenseInfos":[{}],"adaptiveFormats"`, 1), "", "许可"},
		{"page", reload, page, ""},
		{"missing JSON", reload, "<html></html>", "重新加载"},
		{"missing page status", reload, "ytInitialPlayerResponse={}", "重新加载"},
		{"wrong page", reload, strings.Replace(page, songID, "lmnopqrstuv", 1), "重新加载"},
		{"wrong player", strings.Replace(playable, songID, "lmnopqrstuv", 1), "", "重新加载"},
		{"no ID", strings.Replace(playable, songID, "", 1), "", "重新加载"},
		{"login", `{"playabilityStatus":{"status":"LOGIN_REQUIRED"}}`, "", "登录"},
		{"region", `{"playabilityStatus":{"status":"UNPLAYABLE","reason":"This video is not available in your country"}}`, "", "地区"},
		{"region zh", `{"playabilityStatus":{"status":"UNPLAYABLE","reason":"该视频在您所在的国家/地区无法观看。"}}`, "", "地区"},
		{"page age", reload, "ytInitialPlayerResponse=" + `{"playabilityStatus":{"status":"AGE_CHECK_REQUIRED"}}`, "年龄"},
		{"malformed", "not JSON", "", "请求失败"},
		{"age", `{"playabilityStatus":{"status":"AGE_VERIFICATION_REQUIRED"}}`, "", "年龄"},
		{"reload then login", reload, `ytInitialPlayerResponse={"playabilityStatus":{"status":"LOGIN_REQUIRED"}}`, "登录"},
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
					if client["hl"] != "zh-CN" {
						t.Fatalf("public language = %v", client["hl"])
					}
					if req.Header.Get("X-YouTube-Client-Version") != client["clientVersion"] {
						t.Fatal("client version mismatch")
					}
					if len(publicClients) == 4 && (client["userAgent"] != "Mozilla/5.0 (ChromiumStylePlatform) Cobalt/Version" || client["deviceMake"] != nil || client["clientVersion"] != "5.20260707") {
						t.Fatal("wrong tv_downgraded context")
					}
					if len(publicClients) == 5 && client["clientVersion"] != "2.20260708.00.00" {
						t.Fatal("wrong WEB context")
					}
					publicClients = append(publicClients, client["clientName"].(string)+"/"+req.Header.Get("X-YouTube-Client-Name"))
					return reply(tc.player)
				}
				if req.Method != "GET" || req.URL.Path != "/watch" || req.URL.Query().Get("v") != songID || req.URL.Query().Get("hl") != "zh-CN" {
					t.Fatal("unexpected watch request")
				}
				usedPage = true
				return reply(tc.page)
			})
			var out resolved
			call(t, h, "provider.resolve", input, &out)
			if !usedPage || out.Track == nil || out.Track.ID != songID || out.Track.Title != "Song" {
				t.Fatalf("invalid metadata or page request: %+v", out)
			}
			if tc.page == page && !slices.Equal(publicClients, []string{"TVHTML5/7", "VISIONOS/101", "ANDROID/3", "IOS/5", "TVHTML5/7", "WEB/1"}) {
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
	ref := pluginsdk.Ref{ID: songID, URL: "https://youtu.be/" + songID}
	call(t, h, "provider.resolve", map[string]any{"ref": ref}, &out)
	track := out.Track
	want := songRef(songID)
	if out.NoAudio != nil || track == nil || track.Title != "Song" || track.AudioURL == "" ||
		track.ID != songID || track.Provider != providerName || track.URL != ref.URL ||
		track.PageURL != want.PageURL || track.ShareText != want.ShareText || track.DurationMS != 123000 ||
		track.CoverURL != "https://i.ytimg.com/large" || !slices.Equal(track.Artists, []string{"Artist"}) {
		t.Fatal("incomplete public metadata")
	}
	tags := track.TagPayload.(map[string]any)
	if track.TagFormat != pluginsdk.TagFormatID3 || tags["title"] != track.Title || tags["artists"].([]any)[0] != "Artist" {
		t.Fatal("tags do not match public metadata")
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
	var wantLanguage string
	page := `{"INNERTUBE_API_KEY":"public-key","VISITOR_DATA":"visitor-data"}`
	h.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "music.youtube.com" {
			if req.URL.Path == "/youtubei/v1/next" {
				return reply(strings.Replace(localizedQueue, "原名 - Song", "メルト - Melt", 1))
			}
			return reply(strings.Replace(localizedReload, "Song", "メルト", 1))
		}
		if req.URL.Host != "www.youtube.com" || req.Header.Get("Cookie") != "" || req.Header.Get("Authorization") != "" || req.Header.Get("X-Origin") != "" {
			t.Fatal("public request carried credentials")
		}
		if req.Method == http.MethodGet {
			if req.URL.Query().Get("hl") != wantLanguage {
				t.Error("missing configured watch language")
			}
			return reply(page)
		}
		if req.URL.Query().Get("key") != "public-key" || req.Header.Get("X-Goog-Visitor-Id") != "visitor-data" || req.Header.Get("X-YouTube-Client-Name") != "7" {
			t.Fatal("missing public context")
		}
		if req.Header.Get("User-Agent") == "" || req.Header.Get("X-YouTube-Client-Version") == "" || req.Header.Get("Origin") != "https://www.youtube.com" {
			t.Fatal("missing public client headers")
		}
		var payload map[string]any
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if payload["context"].(map[string]any)["client"].(map[string]any)["hl"] != wantLanguage {
			t.Error("missing configured public player language")
		}
		if payload["contentCheckOk"] != nil || payload["racyCheckOk"] != nil || payload["playbackContext"] == nil {
			t.Fatal("unexpected public playback context")
		}
		return reply(playable)
	})
	for _, tc := range []struct{ config, language, title string }{
		{"zh-TW", "zh-TW", "メルト - Melt"},
		{"auto", "ja", "メルト"},
	} {
		h.Config = map[string]string{"language": tc.config}
		call(t, h, "init", nil, nil)
		wantLanguage = tc.language
		var out resolved
		call(t, h, "provider.resolve", input, &out)
		if out.NoAudio != nil || out.Track == nil || out.Track.AudioURL == "" || out.Track.Title != tc.title {
			t.Errorf("unexpected public player result for %s", tc.config)
		}
	}
}

func TestPlaybackRestrictions(t *testing.T) {
	h := fakeAPI(t, func(_ string, _ map[string]any) string {
		return strings.TrimSuffix(localizedReload, "}") + `,"streamingData":{"licenseInfos":[{}]}}`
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

func TestPublicPlaybackContinuesAfterAudioFailure(t *testing.T) {
	h := plugintest.New(t)
	call(t, h, "init", nil, nil)
	clients, probes := 0, 0
	h.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "music.youtube.com" {
			return reply(`{"playabilityStatus":{"status":"UNPLAYABLE","reason":"The page needs to be reloaded."},"videoDetails":{"videoId":"abcdefghijk","title":"Music"}}`)
		}
		if req.Method == http.MethodGet {
			return reply("")
		}
		clients++
		switch clients {
		case 1:
			return reply(strings.Replace(playable, "r.googlevideo.com", "example.org", 1))
		case 2:
			return reply(strings.Replace(playable, "/audio", "/first", 1))
		case 3:
			return reply(playable)
		default:
			t.Fatal("continued after successful probe")
			return nil, nil
		}
	})
	h.ProbeMedia = func(raw string) (pluginsdk.MediaProbe, error) {
		probes++
		if strings.HasSuffix(raw, "/first") {
			return pluginsdk.MediaProbe{Status: http.StatusTooManyRequests}, nil
		}
		return pluginsdk.MediaProbe{Status: http.StatusPartialContent, Prefix: []byte("0000ftypdash")}, nil
	}
	var out resolved
	call(t, h, "provider.resolve", input, &out)
	if clients != 3 || probes != 2 || out.NoAudio != nil || out.Track == nil || !strings.HasSuffix(out.Track.AudioURL, "/audio") {
		t.Fatalf("unexpected fallback, clients=%d probes=%d", clients, probes)
	}
	if out.Track.Title != "Music" || out.Track.DurationMS != 123000 || out.Track.CoverURL == "" || !slices.Equal(out.Track.Artists, []string{"Artist"}) {
		t.Fatal("partial music metadata was lost or not completed")
	}
}

func TestProbeNetworkFailure(t *testing.T) {
	h := plugintest.New(t)
	call(t, h, "init", nil, nil)
	h.Transport = transport(func(*http.Request) (*http.Response, error) { return reply(playable) })
	h.ProbeMedia = func(string) (pluginsdk.MediaProbe, error) { return pluginsdk.MediaProbe{}, context.DeadlineExceeded }
	var out resolved
	err := h.Call("provider.resolve", input, nil, &out)
	if err == nil || !strings.Contains(err.Error(), "context deadline exceeded") || strings.Contains(err.Error(), "googlevideo") || out.NoAudio != nil {
		t.Fatalf("probe: %v", err)
	}
}

func TestPublicPlaybackFailurePriority(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		reason string
	}{
		{"probe denied", http.StatusForbidden, "拒绝访问"},
		{"probe rate limited", http.StatusTooManyRequests, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := plugintest.New(t)
			call(t, h, "init", nil, nil)
			h.Transport = transport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Host == "music.youtube.com" {
					return reply(reload)
				}
				if req.Method == http.MethodGet {
					return reply("ytInitialPlayerResponse=" + playable)
				}
				switch req.Header.Get("X-YouTube-Client-Name") {
				case "7":
					return reply(strings.Replace(playable, "r.googlevideo.com", "example.org", 1))
				case "3":
					return reply(`{"playabilityStatus":{"status":"LOGIN_REQUIRED"}}`)
				}
				return reply(reload)
			})
			h.ProbeMedia = func(string) (pluginsdk.MediaProbe, error) {
				return pluginsdk.MediaProbe{Status: tc.status}, nil
			}
			var out resolved
			err := h.Call("provider.resolve", input, nil, &out)
			if tc.status == http.StatusTooManyRequests {
				if e, ok := errors.AsType[*pluginsdk.Error](err); !ok || e.Code != pluginsdk.CodeRateLimited {
					t.Fatal("lost probe rate limit")
				}
			} else if err != nil || out.Track == nil || out.Track.AudioURL != "" || out.Track.Ext != "" || out.NoAudio == nil || !strings.Contains(out.NoAudio.Reason, tc.reason) {
				t.Fatal("lost probe failure or exposed unverified audio")
			}
		})
	}
}

func TestPublicPlaybackRejectsRedirects(t *testing.T) {
	h := plugintest.New(t)
	call(t, h, "init", map[string]string{"credential": "SAPISID=main"}, nil)
	h.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "music.youtube.com" && req.Method == http.MethodPost && req.URL.Path == "/youtubei/v1/next" {
			return reply("{}")
		}
		if req.URL.Host == "music.youtube.com" && req.Method == http.MethodPost && req.URL.Path == "/youtubei/v1/player" {
			return reply(reload)
		}
		if req.URL.Host != "www.youtube.com" || (req.URL.Path != "/watch" && req.URL.Path != "/youtubei/v1/player") {
			t.Fatal("followed public redirect")
		}
		if req.Header.Get("Cookie") != "" || req.Header.Get("Authorization") != "" || req.Header.Get("X-Origin") != "" {
			t.Fatal("public request carried credentials")
		}
		return &http.Response{StatusCode: http.StatusTemporaryRedirect, Header: http.Header{
			"Location": {"https://music.youtube.com/redirected"}, "Set-Cookie": {"SID=public; Domain=youtube.com"},
		}, Body: http.NoBody}, nil
	})
	var out resolved
	call(t, h, "provider.resolve", input, &out)
	if out.NoAudio == nil || !strings.Contains(out.NoAudio.Reason, "请求失败") {
		t.Fatal("public redirect was not classified as a request failure")
	}
}

func TestPublicPlaybackWithoutMatchingMetadata(t *testing.T) {
	for _, tc := range []struct {
		name, player, code string
	}{
		{"wrong ID", strings.Replace(playable, songID, "lmnopqrstuv", 1), pluginsdk.CodeNotFound},
		{"missing title", strings.Replace(playable, "Song", " ", 1), pluginsdk.CodeNotFound},
		{"public login", `{"playabilityStatus":{"status":"LOGIN_REQUIRED"}}`, ""},
		{"invalid response", "invalid", pluginsdk.CodeInternal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := plugintest.New(t)
			call(t, h, "init", nil, nil)
			h.Transport = transport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Host == "music.youtube.com" {
					return reply(`{"playabilityStatus":{"status":"UNPLAYABLE","reason":"The page needs to be reloaded."}}`)
				}
				if req.Method == http.MethodGet {
					return reply("")
				}
				return reply(tc.player)
			})
			var out resolved
			err := h.Call("provider.resolve", input, nil, &out)
			if tc.code == "" {
				if err != nil || out.NoAudio == nil || !strings.Contains(out.NoAudio.Reason, "登录") || out.Track == nil || out.Track.ID != songID {
					t.Fatal("missing public restriction")
				}
				return
			}
			if e, ok := errors.AsType[*pluginsdk.Error](err); !ok || e.Code != tc.code {
				t.Fatalf("expected %s for missing metadata, got %v", tc.code, err)
			}
		})
	}
}

func TestPublicPlaybackCompletesMetadataAfterProbe(t *testing.T) {
	h := plugintest.New(t)
	call(t, h, "init", nil, nil)
	calls, probes := 0, 0
	h.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "music.youtube.com" {
			return reply(`{"playabilityStatus":{"status":"UNPLAYABLE","reason":"The page needs to be reloaded."}}`)
		}
		if req.Method == http.MethodGet {
			return reply("")
		}
		calls++
		switch calls {
		case 1:
			return reply(strings.Replace(playable, "Song", "", 1))
		case 2:
			return reply(strings.Replace(playable, songID, "lmnopqrstuv", 1))
		default:
			return reply(reload)
		}
	})
	h.ProbeMedia = func(string) (pluginsdk.MediaProbe, error) {
		probes++
		return pluginsdk.MediaProbe{Status: 206, Prefix: []byte("0000ftypdash")}, nil
	}
	var out resolved
	call(t, h, "provider.resolve", input, &out)
	if calls != 3 || probes != 1 || out.Track == nil || out.Track.Title != "Song" || out.Track.AudioURL == "" || out.NoAudio != nil {
		t.Fatal("did not combine matching metadata and audio")
	}
}

func TestShortCallAllowsFirstProbe(t *testing.T) {
	h := fakeAPI(t, func(string, map[string]any) string { return playable })
	setter, ok := any(h).(interface{ SetDeadline(time.Time) })
	if !ok {
		t.Skip("当前 SDK 未提供调用截止时间")
	}
	setter.SetDeadline(time.Now().Add(500 * time.Millisecond))
	probes := 0
	h.ProbeMedia = func(string) (pluginsdk.MediaProbe, error) {
		probes++
		return pluginsdk.MediaProbe{Status: 206, Prefix: []byte("0000ftypisom")}, nil
	}
	var out resolved
	call(t, h, "provider.resolve", input, &out)
	if probes != 1 || out.Track == nil || out.Track.AudioURL == "" {
		t.Fatalf("probes = %d, result = %+v", probes, out)
	}
}

func TestPublicPlayerDeadlineErrors(t *testing.T) {
	for _, test := range []struct{ name, want string }{
		{"last player", "context deadline exceeded"},
		{"page failure before cutoff", "HTTP 502"},
		{"script", "context deadline exceeded"},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := plugintest.New(t)
				call(t, h, "init", nil, nil)
				if test.want == "HTTP 502" {
					setter, ok := any(h).(interface{ SetDeadline(time.Time) })
					if !ok {
						t.Skip("当前 SDK 未提供调用截止时间")
					}
					setter.SetDeadline(time.Now().Add(1500 * time.Millisecond))
				}
				requests := 0
				h.Transport = transport(func(req *http.Request) (*http.Response, error) {
					if req.URL.Host == "music.youtube.com" {
						if test.name == "script" {
							return reply(strings.Replace(playable, "/audio", "/audio?n=test", 1))
						}
						return reply(reload)
					}
					if test.name == "script" {
						return nil, context.DeadlineExceeded
					}
					if req.Method == http.MethodGet {
						if test.want == "HTTP 502" {
							time.Sleep(700 * time.Millisecond)
							return &http.Response{StatusCode: 502, Body: http.NoBody}, nil
						}
						return reply("")
					}
					requests++
					if requests == len(publicPlayerClients) {
						return nil, context.DeadlineExceeded
					}
					return reply(reload)
				})
				if err := h.Call("provider.resolve", input, nil, nil); err == nil || !strings.Contains(err.Error(), test.want) {
					t.Fatalf("got %v, want %s", err, test.want)
				}
			})
		})
	}
}

func TestShortCallSkipsAlternatePlayers(t *testing.T) {
	h := fakeAPI(t, func(string, map[string]any) string { return reload })
	setter, ok := any(h).(interface{ SetDeadline(time.Time) })
	if !ok {
		t.Skip("当前 SDK 未提供调用截止时间")
	}
	setter.SetDeadline(time.Now().Add(500 * time.Millisecond))
	err := h.Call("provider.resolve", input, nil, nil)
	if e, ok := errors.AsType[*pluginsdk.Error](err); !ok || e.Code != pluginsdk.CodeInternal || !strings.Contains(e.Message, "剩余时间") {
		t.Fatalf("error = %v", err)
	}
}
