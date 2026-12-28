package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk"
	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk/plugintest"
)

const songID = "abcdefghijk"

var input = map[string]any{"ref": pluginsdk.Ref{Provider: "youtubemusic", ID: songID}}

func fakeAPI(t *testing.T, respond func(string, map[string]any) string) *plugintest.Host {
	t.Helper()
	h := plugintest.New(t)
	call(t, h, "init", nil, nil)
	h.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if req.Method != "POST" || req.URL.Host != "music.youtube.com" || req.Header.Get("Cookie") != "" {
			t.Fatal("unexpected HTTP request")
		}
		var payload map[string]any
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		return reply(respond(strings.TrimPrefix(req.URL.Path, "/youtubei/v1/"), payload))
	})
	return h
}

func TestSearchPagination(t *testing.T) {
	const row = `{"musicResponsiveListItemRenderer":{
        "playlistItemData":{"videoId":"%s"},
        "flexColumns":[
            {"musicResponsiveListItemFlexColumnRenderer":{"text":{"runs":[{"text":"Song"}]}}},
            {"musicResponsiveListItemFlexColumnRenderer":{"text":{"runs":[
                {"text":"A","navigationEndpoint":{"browseEndpoint":{"browseId":"UC1"}}},
                {"text":" & "},{"text":"B","navigationEndpoint":{"browseEndpoint":{"browseId":"UC2"}}},
                {"text":" • Album • 1:02:03"}]}}},
            {"musicResponsiveListItemFlexColumnRenderer":{"text":{"simpleText":"100 plays"}}}
        ]}}`
	first := fmt.Sprintf(row, "abcdefghijk")
	second := fmt.Sprintf(row, "lmnopqrstuv")
	h := fakeAPI(t, func(endpoint string, payload map[string]any) string {
		if endpoint != "search" {
			t.Fatal(endpoint)
		}
		if payload["continuation"] == "next" {
			return `{"continuationContents":{"musicShelfContinuation":{"contents":[` + first + "," + second + `]}}}`
		}
		if payload["query"] != "Song" || payload["params"] != songsFilter {
			t.Fatal("wrong search payload")
		}
		return `{"contents":{"tabbedSearchResultsRenderer":{"tabs":[{"tabRenderer":{"content":{"sectionListRenderer":{"contents":[{"musicShelfRenderer":{
            "contents":[` + first + `],"continuations":[{"nextContinuationData":{"continuation":"next"}}]
        }}]}}}}]}}}`
	})
	var result struct {
		Items []pluginsdk.TrackSummary
		Total int
	}
	call(t, h, "provider.search", map[string]any{"keyword": " Song ", "limit": 1, "offset": 1}, &result)
	if result.Total != 2 || len(result.Items) != 1 {
		t.Fatalf("bad page %+v", result)
	}
	song := result.Items[0]
	if song.ID != "lmnopqrstuv" || song.Title != "Song" || !slices.Equal(song.Artists, []string{"A", "B"}) || song.Album != "Album" || song.DurationMS != 3723000 {
		t.Fatalf("summary %+v", song)
	}
}

const playerDetails = `"videoDetails":{"videoId":"abcdefghijk","title":"Song","author":"Artist - Topic","lengthSeconds":"123","thumbnail":{"thumbnails":[{"url":"https://i.ytimg.com/large","width":512,"height":512},{"url":"https://i.ytimg.com/small","width":64,"height":64}]}}`

type resolved struct {
	Track   *pluginsdk.Track
	NoAudio *pluginsdk.NoAudio `json:"no_audio"`
}

func TestMetadataAndResolve(t *testing.T) {
	const streams = `"streamingData":{
        "adaptiveFormats":[
            {"mimeType":"audio/webm; codecs=opus","url":"https://r.googlevideo.com/webm","bitrate":256000},
            {"mimeType":"audio/mp4","url":"https://r.googlevideo.com/low","bitrate":64000}
        ],
        "formats":[
            {"mimeType":"audio/mp4; codecs=\"mp4a.40.2\"","url":"https://r.googlevideo.com/videoplayback?x=1&y=2","averageBitrate":128000,"bitrate":155000,"contentLength":"123456"},
            {"mimeType":"audio/webm","url":"https://r.googlevideo.com/opus","bitrate":320000}
        ]}`
	h := fakeAPI(t, func(endpoint string, payload map[string]any) string {
		if endpoint == "next" {
			return "{}"
		}
		if endpoint != "player" || payload["videoId"] != songID {
			t.Fatalf("unexpected request %s", endpoint)
		}
		return `{"playabilityStatus":{"status":"OK"},` + playerDetails + "," + streams + "}"
	})
	var meta struct{ Track pluginsdk.TrackSummary }
	call(t, h, "provider.metadata", input, &meta)
	if meta.Track.DurationMS != 123000 || !slices.Equal(meta.Track.Artists, []string{"Artist"}) || meta.Track.ID != songID {
		t.Fatalf("metadata %+v", meta)
	}
	var out resolved
	call(t, h, "provider.resolve", input, &out)
	track := out.Track
	if track == nil || out.NoAudio != nil || track.Ext != "m4a" || track.BitRate != 128000 || track.Size != 123456 || track.AudioURL != "https://r.googlevideo.com/videoplayback?x=1&y=2" || track.CoverURL != "https://i.ytimg.com/large" || track.TagFormat != pluginsdk.TagFormatID3 {
		t.Fatalf("track %+v", track)
	}
}

func TestPlaybackStatusLog(t *testing.T) {
	h := fakeAPI(t, func(_ string, _ map[string]any) string {
		return fmt.Sprintf(`{%s,"playabilityStatus":{"status":"UNPLAYABLE","reason":"upstream detail"}}`, playerDetails)
	})
	var out resolved
	call(t, h, "provider.resolve", input, &out)
	if out.NoAudio == nil || strings.Contains(out.NoAudio.Reason, "upstream detail") {
		t.Fatalf("unexpected user message: %+v", out.NoAudio)
	}
	for _, entry := range h.Logs {
		if entry.Level == pluginsdk.LevelDebug && strings.Contains(entry.Message, "UNPLAYABLE upstream detail") {
			return
		}
	}
	t.Fatalf("missing playback detail: %+v", h.Logs)
}

func TestBlockedAudio(t *testing.T) {
	const direct = `{"mimeType":"audio/mp4","url":"https://r.googlevideo.com/audio"}`
	for _, tc := range []struct{ status, format string }{
		{"LOGIN_REQUIRED", direct}, {"UNPLAYABLE", direct},
		{"OK", `{"mimeType":"audio/mp4","signatureCipher":"protected"}`},
		{"OK", `{"mimeType":"audio/mp4","url":"https://r.googlevideo.com/audio","cipher":"protected"}`},
		{"OK", `{"mimeType":"audio/mp4","url":"https://r.googlevideo.com/audio","drmFamilies":["widevine"]}`},
		{"OK", `{"mimeType":"audio/mp4","url":"https://r.googlevideo.com/audio","isEncrypted":true}`},
		{"OK", `{"mimeType":"video/mp4","url":"https://r.googlevideo.com/audio"}`},
		{"OK", `{"mimeType":"audio/mp4","url":"https://r.googlevideo.com.example.org/audio"}`},
	} {
		h := fakeAPI(t, func(_ string, _ map[string]any) string {
			return fmt.Sprintf(`{%s,"playabilityStatus":{"status":"%s"},"streamingData":{"adaptiveFormats":[%s]}}`, playerDetails, tc.status, tc.format)
		})
		var out resolved
		call(t, h, "provider.resolve", input, &out)
		if out.NoAudio == nil || out.NoAudio.Reason == "" || out.Track == nil || out.Track.Title != "Song" || out.Track.AudioURL != "" {
			t.Fatalf("expected metadata with no_audio: %v", tc)
		}
	}
}

func TestLyrics(t *testing.T) {
	body := `{"contents":{"sectionListRenderer":{"contents":[{"musicDescriptionShelfRenderer":{"description":{"runs":[{"text":"first\n"},{"text":"second"}]}}}]}}}`
	h := fakeAPI(t, func(endpoint string, payload map[string]any) string {
		switch endpoint {
		case "next":
			return `{"contents":{"singleColumnMusicWatchNextResultsRenderer":{"tabbedRenderer":{"watchNextTabbedResultsRenderer":{"tabs":[
                {"tabRenderer":{"content":{"musicQueueRenderer":{"content":{"playlistPanelRenderer":{"contents":[
                    {"playlistPanelVideoRenderer":{"videoId":"abcdefghijk","title":{"runs":[{"text":"Song"}]},"longBylineText":{"simpleText":"A • Album • 2019"}}}
                ]}}}}}},
                {"tabRenderer":{"endpoint":{"browseEndpoint":{"browseId":"MPLYt_test"}}}}
            ]}}}}}`
		case "player":
			return `{` + playerDetails + `}`
		case "browse":
			if payload["browseId"] != "MPLYt_test" {
				t.Fatal("wrong lyrics tab")
			}
			return body
		}
		t.Fatalf("unexpected endpoint %s", endpoint)
		return ""
	})
	var meta struct{ Track pluginsdk.TrackSummary }
	call(t, h, "provider.metadata", input, &meta)
	if meta.Track.DurationMS != 123000 || meta.Track.Album != "Album" || !slices.Equal(meta.Track.Artists, []string{"A"}) {
		t.Fatalf("incomplete metadata: %+v", meta)
	}
	var l pluginsdk.Lyric
	call(t, h, "provider.lyrics", input, &l)
	if l.Title != "Song" || l.Album != "Album" || !slices.Equal(l.Artists, []string{"A"}) || l.LRC != "first\nsecond" {
		t.Fatalf("lyric %+v", l)
	}
	body = `{"contents":{"messageRenderer":{}}}`
	err := h.Call("provider.lyrics", input, nil, nil)
	if e, ok := errors.AsType[*pluginsdk.Error](err); !ok || e.Code != pluginsdk.CodeNotFound {
		t.Fatalf("missing lyrics: %v", err)
	}
}

func TestPlayerLoginRequired(t *testing.T) {
	response := `{"playabilityStatus":{"status":"LOGIN_REQUIRED","reason":"Sign in to confirm you’re not a bot"}}`
	h := fakeAPI(t, func(_ string, _ map[string]any) string { return response })
	err := h.Call("provider.resolve", input, nil, nil)
	if e, ok := errors.AsType[*pluginsdk.Error](err); !ok || e.Code != pluginsdk.CodeAuthRequired {
		t.Fatalf("login required: %v", err)
	}
	if !slices.ContainsFunc(h.Logs, func(entry plugintest.LogEntry) bool {
		return entry.Level == pluginsdk.LevelDebug && strings.Contains(entry.Message, "LOGIN_REQUIRED Sign in")
	}) {
		t.Fatalf("missing login status: %+v", h.Logs)
	}
}

const localizedQueue = `{"contents":{"singleColumnMusicWatchNextResultsRenderer":{"tabbedRenderer":{"watchNextTabbedResultsRenderer":{"tabs":[
    {"tabRenderer":{"content":{"musicQueueRenderer":{"content":{"playlistPanelRenderer":{"contents":[
        {"playlistPanelVideoRenderer":{"videoId":"lmnopqrstuv","title":{"simpleText":"Wrong"}}},
        {"playlistPanelVideoRenderer":{"videoId":"abcdefghijk","title":{"simpleText":"原名 - Song"},"lengthText":{"simpleText":"2:04"},"longBylineText":{"simpleText":"歌手 • 专辑 • 2024年"}}}
    ]}}}}}}
]}}}}}`

func TestResolveQueueMetadata(t *testing.T) {
	for _, tc := range []struct{ name, queue, title, artist, album string }{
		{"localized", localizedQueue, "原名 - Song", "歌手", "专辑"},
		{"missing artist", strings.Replace(localizedQueue, "歌手 • 专辑 • 2024年", "", 1), "原名 - Song", "Artist", ""},
		{"other video", strings.Replace(localizedQueue, songID, "xxxxxxxxxxx", 1), "Song", "Artist", ""},
		{"invalid response", "invalid", "Song", "Artist", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := fakeAPI(t, func(endpoint string, payload map[string]any) string {
				if endpoint == "player" {
					return playable
				}
				if endpoint != "next" || payload["videoId"] != songID {
					t.Fatal("unexpected queue request")
				}
				return tc.queue
			})
			var out resolved
			call(t, h, "provider.resolve", input, &out)
			track := out.Track
			if out.NoAudio != nil || track == nil || track.AudioURL == "" || track.Title != tc.title || !slices.Equal(track.Artists, []string{tc.artist}) || track.Album != tc.album ||
				track.DurationMS != 123000 || track.CoverURL != "https://i.ytimg.com/large" {
				t.Fatal("unexpected resolved metadata")
			}
			tags := track.TagPayload.(map[string]any)
			if tags["title"] != tc.title || tags["album"] != tc.album || tags["artists"].([]any)[0] != tc.artist {
				t.Fatal("inconsistent tags")
			}
		})
	}
}

func TestResolveStopsOnQueueRestriction(t *testing.T) {
	for status, code := range map[int]string{http.StatusTooManyRequests: pluginsdk.CodeRateLimited, http.StatusUnauthorized: pluginsdk.CodeAuthRequired} {
		h := plugintest.New(t)
		call(t, h, "init", nil, nil)
		h.Transport = transport(func(req *http.Request) (*http.Response, error) {
			if req.URL.Path != "/youtubei/v1/next" {
				t.Fatal("requested player after queue restriction")
			}
			return &http.Response{StatusCode: status, Body: http.NoBody}, nil
		})
		err := h.Call("provider.resolve", input, nil, nil)
		if e, ok := errors.AsType[*pluginsdk.Error](err); !ok || e.Code != code {
			t.Errorf("HTTP %d: expected %s, got %v", status, code, err)
		}
	}
}

func TestQueueMetadata(t *testing.T) {
	h := fakeAPI(t, func(endpoint string, payload map[string]any) string {
		if endpoint != "next" || payload["videoId"] != songID {
			t.Fatal(endpoint)
		}
		return `{"contents":{"singleColumnMusicWatchNextResultsRenderer":{"tabbedRenderer":{"watchNextTabbedResultsRenderer":{"tabs":[
            {"tabRenderer":{"content":{"musicQueueRenderer":{"content":{"playlistPanelRenderer":{"contents":[
                {"playlistPanelVideoRenderer":{"videoId":"lmnopqrstuv","title":{"simpleText":"Wrong"}}},
                {"playlistPanelVideoRenderer":{"videoId":"abcdefghijk","title":{"simpleText":"Song"},"lengthText":{"simpleText":"3:33"},"longBylineText":{"simpleText":"Artist • 1.8B views • 19M likes"}}}
            ]}}}}}}
        ]}}}}}`
	})
	var meta struct{ Track pluginsdk.TrackSummary }
	call(t, h, "provider.metadata", input, &meta)
	if meta.Track.ID != songID || meta.Track.Title != "Song" || meta.Track.DurationMS != 213000 || meta.Track.Album != "" || !slices.Equal(meta.Track.Artists, []string{"Artist"}) {
		t.Fatalf("queue metadata %+v", meta)
	}
}

func TestLocalizedQueueCredits(t *testing.T) {
	for _, count := range []string{"1.8亿次观看", "180萬次播放", "180万 回視聴", "조회수 123만회"} {
		var song pluginsdk.TrackSummary
		textRuns{SimpleText: "Artist • " + count}.credits(&song)
		if song.Album != "" {
			t.Errorf("play count used as album: %s", song.Album)
		}
	}
}

func TestSearchCreditsWithoutChannel(t *testing.T) {
	var runs textRuns
	if err := json.Unmarshal([]byte(`{"runs":[
		{"text":"KAROL G","navigationEndpoint":{"browseEndpoint":{"browseId":"UC1"}}},
		{"text":", "},{"text":"Judeline"},{"text":" & "},
		{"text":"rusowsky","navigationEndpoint":{"browseEndpoint":{"browseId":"UC2"}}},
		{"text":" • "},{"text":"Album"},{"text":" • "},{"text":"3:46"}
	]}`), &runs); err != nil {
		t.Fatal(err)
	}
	var song pluginsdk.TrackSummary
	runs.credits(&song)
	if !slices.Equal(song.Artists, []string{"KAROL G", "Judeline", "rusowsky"}) || song.Album != "Album" || song.DurationMS != 226000 {
		t.Fatalf("credits = %+v", song)
	}
}

func TestMusicLanguage(t *testing.T) {
	want := "zh-CN"
	h := fakeAPI(t, func(endpoint string, payload map[string]any) string {
		client := payload["context"].(map[string]any)["client"].(map[string]any)
		if client["hl"] != want || client["gl"] != "US" {
			t.Errorf("%s: hl=%v gl=%v, want %s US", endpoint, client["hl"], client["gl"], want)
		}
		if endpoint == "player" {
			return playable
		}
		return "{}"
	})
	call(t, h, "provider.search", map[string]any{"keyword": "Song", "limit": 1}, nil)
	for _, tc := range []struct{ language, expected string }{{" ja ", "ja"}, {"", "zh-CN"}} {
		h.Config = map[string]string{"language": tc.language}
		call(t, h, "init", nil, nil)
		want = tc.expected
		call(t, h, "provider.resolve", input, nil)
	}
}

func TestAutomaticPlayerLanguage(t *testing.T) {
	for _, tc := range []struct {
		title, artist, locale, player, want string
	}{
		{"理想的パラドクスとは - Ideal Paradox", "TOGENASHI TOGEARI", "ja", "理想的パラドクスとは", "理想的パラドクスとは"},
		{"봄날 - Spring Day", "BTS", "ko", "봄날", "봄날"},
		{"春날の歌", "A", "ja", "春の歌", "春の歌"},
		{"晴天", "周杰倫", "zh-CN", "Sunny Day", "晴天"},
		{"素直未満 - sunaomiman", "FUMINO", "zh-CN", "sunaomiman", "素直未満 - sunaomiman"},
		{"残響散歌", "エメ", "ja", "残響散歌", "残響散歌"},
		{"夜信", "아이유", "ko", "밤편지", "밤편지"},
		{"Viva La Vida", "Coldplay", "en", "Viva La Vida", "Viva La Vida"},
		{"Группа крови", "Кино", "zh-CN", "Blood Type", "Группа крови"},
		{"メルト (Remix)", "A", "ja", "", "メルト (Remix)"},
	} {
		t.Run(tc.title, func(t *testing.T) {
			var calls []string
			h := fakeAPI(t, func(endpoint string, payload map[string]any) string {
				client := payload["context"].(map[string]any)["client"].(map[string]any)
				calls = append(calls, endpoint+":"+client["hl"].(string))
				if endpoint == "next" {
					return strings.NewReplacer("原名 - Song", tc.title, "歌手", tc.artist).Replace(localizedQueue)
				}
				return strings.Replace(playable, "Song", tc.player, 1)
			})
			var out resolved
			call(t, h, "provider.resolve", input, &out)
			if !slices.Equal(calls, []string{"next:zh-CN", "player:" + tc.locale}) {
				t.Fatalf("requests %v", calls)
			}
			if out.NoAudio != nil || out.Track == nil || out.Track.Title != tc.want || out.Track.TagPayload.(map[string]any)["title"] != tc.want {
				t.Fatalf("expected title and tags %q", tc.want)
			}
		})
	}
}

func TestRecordingLocale(t *testing.T) {
	h := fakeAPI(t, func(endpoint string, payload map[string]any) string {
		client := payload["context"].(map[string]any)["client"].(map[string]any)
		if client["hl"] != "ko" {
			t.Errorf("unexpected language: %v", client["hl"])
		}
		switch endpoint {
		case "player":
			return "{" + playerDetails + "}"
		case "search":
			return "{}"
		default:
			t.Fatalf("unexpected endpoint %q", endpoint)
			return ""
		}
	})
	call(t, h, "provider.search_locale", map[string]any{"keyword": "Song", "limit": 1, "locale": "ko"}, nil)
	var result struct{ Track pluginsdk.TrackSummary }
	call(t, h, "provider.recording", map[string]any{"ref": pluginsdk.Ref{ID: songID}, "locale": "ko"}, &result)
	if result.Track.ID != songID || result.Track.DurationMS != 123000 {
		t.Fatalf("recording: %+v", result)
	}
}

func TestSearchStopsAtLimit(t *testing.T) {
	h := fakeAPI(t, func(endpoint string, payload map[string]any) string {
		if payload["continuation"] != nil {
			t.Fatal("fetched past requested page")
		}
		return `{"continuationContents":{"musicShelfContinuation":{"contents":[{"musicResponsiveListItemRenderer":{"playlistItemData":{"videoId":"abcdefghijk"},"flexColumns":[{"musicResponsiveListItemFlexColumnRenderer":{"text":{"simpleText":"Song"}}},{"musicResponsiveListItemFlexColumnRenderer":{"text":{"runs":[{"text":"Song • "},{"text":"A","navigationEndpoint":{"browseEndpoint":{"browseId":"UC1"}}},{"text":" y "},{"text":"B","navigationEndpoint":{"browseEndpoint":{"browseId":"UC2"}}},{"text":" • Album • 3:00"}]}}}]}}],"continuations":[{"nextContinuationData":{"continuation":"next"}}]}}}`
	})
	var out struct {
		Items []pluginsdk.TrackSummary
		Total int
	}
	call(t, h, "provider.search", map[string]any{"keyword": "Song", "limit": 1}, &out)
	if out.Total != 1 || len(out.Items) != 1 || !slices.Equal(out.Items[0].Artists, []string{"A", "B"}) || out.Items[0].Album != "Album" {
		t.Fatalf("result: %+v", out)
	}
}

func TestResolveAudioTrackPreferenceAndProbe(t *testing.T) {
	h := fakeAPI(t, func(_ string, _ map[string]any) string {
		return `{"playabilityStatus":{"status":"OK"},` + playerDetails + `,"streamingData":{"adaptiveFormats":[
			{"mimeType":"audio/mp4","url":"https://r.googlevideo.com/descriptive","audioTrack":{"displayName":"English descriptive","audioIsDefault":true},"bitrate":300000},
			{"mimeType":"audio/mp4","url":"https://r.googlevideo.com/dub","bitrate":256000},
			{"mimeType":"audio/mp4","url":"https://r.googlevideo.com/default","audioTrack":{"audioIsDefault":true},"bitrate":128000,"contentLength":"1234"},
			{"mimeType":"audio/webm","url":"https://r.googlevideo.com/original","audioTrack":{"displayName":"Japanese Original"},"bitrate":96000,"contentLength":"9876"}
		]}}`
	})
	var probes []string
	h.ProbeMedia = func(raw string) (pluginsdk.MediaProbe, error) {
		probes = append(probes, strings.TrimPrefix(raw, "https://r.googlevideo.com/"))
		if len(probes) == 1 {
			return pluginsdk.MediaProbe{Status: http.StatusForbidden}, nil
		}
		return pluginsdk.MediaProbe{Status: http.StatusPartialContent, Prefix: []byte("0000ftypdash")}, nil
	}
	var out resolved
	call(t, h, "provider.resolve", input, &out)
	if !slices.Equal(probes, []string{"original", "default"}) || out.NoAudio != nil || out.Track == nil ||
		!strings.HasSuffix(out.Track.AudioURL, "/default") || out.Track.Ext != "m4a" || out.Track.BitRate != 128000 || out.Track.Size != 1234 {
		t.Fatal("failed to select the verified default track after the original failed")
	}
}
