package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk"
	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk/plugintest"
)

const fakePlayerJS = `var _yt_player={};(function(g){
var aa, helper, JP;
aa="set{get{yf{clone".split("{");
helper=function(x){return x+"!";};
g.Url=function(){this.q={};};
g.Url.prototype.value=1;
g.Url.prototype.set=function(k,v){this.q[k]=v;};
g.Url.prototype.get=function(k){return this.q[k];};
g.Url.prototype.yf=function(){
if(this.q.s)this.q.s+="S";
if(this.q.n)this.q.n="N"+this.q.n;
};
g.Url.prototype.clone=function(){};
JP=function(a,b,c){
var u=new g.Url();
u.set("alr","yes");
if(c)u.set(b,c);
return u;
};
})(_yt_player);`

func TestPlayerSolverExtraction(t *testing.T) {
	windowStmt := []byte("var window=this;")
	if !isWindowThisStatement(windowStmt, jsStmt{start: 0, end: len(windowStmt)}) {
		t.Fatal("minified window alias statement not recognized")
	}
	reduced, err := extractPlayerSolver([]byte(fakePlayerJS))
	if err != nil {
		t.Fatal(err)
	}
	solver, err := newJSSolver(string(reduced))
	if err != nil {
		t.Fatal(err)
	}
	sig, err := solver.Signature("xyz")
	if err != nil || sig != "xyzS" {
		t.Fatalf("signature = %q, %v", sig, err)
	}
	n, err := solver.N("abc")
	if err != nil || n != "Nabc" {
		t.Fatalf("n = %q, %v", n, err)
	}
}

func TestCipherResolveAndSolverCache(t *testing.T) {
	h := plugintest.New(t)
	h.Config = map[string]string{"cookie": "SAPISID=test; SID=session"}
	call(t, h, "init", nil, nil)
	// 语法有效但缺少 __YM.solve 的缓存必须触发重新下载和覆盖。
	h.KV["player_solver"] = []byte("solver1:12345678\nvar x=1;")

	cipher := url.Values{
		"url": {"https://rr1.googlevideo.com/videoplayback?itag=140&n=abc"},
		"sp":  {"sig"},
		"s":   {"xyz"},
	}.Encode()
	cipherJSON, err := json.Marshal(cipher)
	if err != nil {
		t.Fatal(err)
	}
	player := `{"playabilityStatus":{"status":"OK"},` + playerDetails + `,"streamingData":{"adaptiveFormats":[{"mimeType":"audio/mp4","signatureCipher":` + string(cipherJSON) + `,"bitrate":128000,"averageBitrate":128000,"contentLength":"123456"}]}}`
	requests := map[string]int{}
	version := "12345678"
	h.Transport = transport(func(req *http.Request) (*http.Response, error) {
		key := req.Method + " " + req.URL.Host + req.URL.Path
		requests[key]++
		if req.URL.Host == "www.youtube.com" && (req.Header.Get("Cookie") != "" || req.Header.Get("Authorization") != "" || req.Header.Get("X-Origin") != "") {
			t.Fatal("player script request carried session credentials")
		}
		switch {
		case req.URL.Host == "music.youtube.com" && (req.URL.Path == "/youtubei/v1/player" || req.URL.Path == "/youtubei/v1/next"):
			if req.Header.Get("Cookie") != "SAPISID=test; SID=session" || !strings.HasPrefix(req.Header.Get("Authorization"), "SAPISIDHASH ") || req.Header.Get("X-Origin") != origin {
				t.Fatal("music request lost session headers")
			}
			if req.URL.Path == "/youtubei/v1/next" {
				return reply(localizedQueue)
			}
			return reply(player)
		case req.URL.Host == "www.youtube.com" && req.URL.Path == "/iframe_api":
			return reply(`var scriptUrl = 'https:\/\/www.youtube.com\/s\/player\/` + version + `\/www-widgetapi.js';`)
		case req.URL.Host == "www.youtube.com" && strings.Contains(req.URL.Path, "/s/player/"+version+"/"):
			return reply(fakePlayerJS)
		}
		t.Fatalf("unexpected request %s", key)
		return nil, nil
	})

	var out resolved
	call(t, h, "provider.resolve", input, &out)
	if out.NoAudio != nil || out.Track == nil || out.Track.Ext != "m4a" || out.Track.Size != 123456 || out.Track.BitRate != 128000 {
		t.Fatalf("unexpected resolve %+v", out)
	}
	u, err := url.Parse(out.Track.AudioURL)
	if err != nil || u.Query().Get("sig") != "xyzS" || u.Query().Get("n") != "Nabc" {
		t.Fatalf("unexpected audio URL %v", err)
	}
	if raw := string(h.KV["player_solver"]); !strings.HasPrefix(raw, "solver1:12345678\n") {
		t.Fatal("solver cache not updated")
	}
	firstBase := requests["GET www.youtube.com/s/player/12345678/player_ias.vflset/en_US/base.js"]
	if firstBase != 1 {
		t.Fatalf("base script requests = %d", firstBase)
	}

	var again resolved
	call(t, h, "provider.resolve", input, &again)
	if again.Track == nil || again.Track.AudioURL == "" {
		t.Fatal("missing cached resolve")
	}
	if got := requests["GET www.youtube.com/s/player/12345678/player_ias.vflset/en_US/base.js"]; got != 1 {
		t.Fatalf("cached resolve fetched base script %d times", got)
	}
	if got := requests["GET www.youtube.com/iframe_api"]; got != 2 {
		t.Fatalf("iframe_api requests = %d", got)
	}

	version = "87654321"
	var upgraded resolved
	call(t, h, "provider.resolve", input, &upgraded)
	if upgraded.Track == nil || upgraded.Track.AudioURL == "" {
		t.Fatal("missing resolve after player version change")
	}
	newBaseKey := fmt.Sprintf("GET www.youtube.com/s/player/%s/player_ias.vflset/en_US/base.js", version)
	if got := requests[newBaseKey]; got != 1 {
		t.Fatalf("new player script requests = %d", got)
	}
	if raw := string(h.KV["player_solver"]); !strings.HasPrefix(raw, "solver1:"+version+"\n") {
		t.Fatal("solver cache version not updated")
	}
}

func TestCipherFormatsAndFallbacks(t *testing.T) {
	t.Run("legacy cipher with default sp", func(t *testing.T) {
		h := plugintest.New(t)
		call(t, h, "init", nil, nil)
		cipher := url.Values{
			"url": {"https://rr1.googlevideo.com/videoplayback?itag=140&n=abc"},
			"s":   {"xyz"},
		}.Encode()
		cipherJSON, _ := json.Marshal(cipher)
		player := `{"playabilityStatus":{"status":"OK"},` + playerDetails + `,"streamingData":{"adaptiveFormats":[{"mimeType":"audio/mp4","cipher":` + string(cipherJSON) + `}]}}`
		h.Transport = transport(func(req *http.Request) (*http.Response, error) {
			switch {
			case req.URL.Host == "music.youtube.com":
				return reply(player)
			case req.URL.Host == "www.youtube.com" && req.URL.Path == "/iframe_api":
				return reply(`var scriptUrl = 'https:\/\/www.youtube.com\/s\/player\/12345678\/www-widgetapi.js';`)
			case req.URL.Host == "www.youtube.com":
				return reply(fakePlayerJS)
			}
			t.Fatalf("unexpected request %s", req.URL)
			return nil, nil
		})
		var out resolved
		call(t, h, "provider.resolve", input, &out)
		if out.NoAudio != nil || out.Track == nil {
			t.Fatalf("unexpected resolve %+v", out)
		}
		u, err := url.Parse(out.Track.AudioURL)
		if err != nil || u.Query().Get("signature") != "xyzS" || u.Query().Get("n") != "Nabc" {
			t.Fatalf("unexpected audio URL %v", err)
		}
	})

	t.Run("empty n skips solver", func(t *testing.T) {
		h := plugintest.New(t)
		call(t, h, "init", nil, nil)
		player := `{"playabilityStatus":{"status":"OK"},` + playerDetails + `,"streamingData":{"adaptiveFormats":[{"mimeType":"audio/mp4","url":"https://rr1.googlevideo.com/videoplayback?itag=140&n=","bitrate":128000}]}}`
		scriptRequests := 0
		h.Transport = transport(func(req *http.Request) (*http.Response, error) {
			if req.URL.Host == "music.youtube.com" {
				return reply(player)
			}
			scriptRequests++
			t.Fatalf("unexpected script request %s", req.URL)
			return nil, nil
		})
		var out resolved
		call(t, h, "provider.resolve", input, &out)
		if out.NoAudio != nil || out.Track == nil || out.Track.AudioURL == "" {
			t.Fatalf("unexpected resolve %+v", out)
		}
		u, _ := url.Parse(out.Track.AudioURL)
		if !u.Query().Has("n") || u.Query().Get("n") != "" {
			t.Fatalf("empty n changed: %s", out.Track.AudioURL)
		}
		if scriptRequests != 0 {
			t.Fatal("solver requested for empty n")
		}
	})

	t.Run("direct url n parameter", func(t *testing.T) {
		h := plugintest.New(t)
		call(t, h, "init", nil, nil)
		player := `{"playabilityStatus":{"status":"OK"},` + playerDetails + `,"streamingData":{"adaptiveFormats":[{"mimeType":"audio/mp4","url":"https://rr1.googlevideo.com/videoplayback?itag=140&n=abc","bitrate":128000}]}}`
		h.Transport = transport(func(req *http.Request) (*http.Response, error) {
			switch {
			case req.URL.Host == "music.youtube.com":
				return reply(player)
			case req.URL.Host == "www.youtube.com" && req.URL.Path == "/iframe_api":
				return reply(`var scriptUrl = 'https:\/\/www.youtube.com\/s\/player\/12345678\/www-widgetapi.js';`)
			case req.URL.Host == "www.youtube.com":
				return reply(fakePlayerJS)
			}
			t.Fatalf("unexpected request %s", req.URL)
			return nil, nil
		})
		var out resolved
		call(t, h, "provider.resolve", input, &out)
		if out.NoAudio != nil || out.Track == nil {
			t.Fatalf("unexpected resolve %+v", out)
		}
		u, err := url.Parse(out.Track.AudioURL)
		if err != nil || u.Query().Get("n") != "Nabc" {
			t.Fatalf("unexpected audio URL %v", err)
		}
	})

	t.Run("reserved sp parameter rejected", func(t *testing.T) {
		h := plugintest.New(t)
		call(t, h, "init", nil, nil)
		cipher := url.Values{
			"url": {"https://rr1.googlevideo.com/videoplayback?itag=140"},
			"sp":  {"n"},
			"s":   {"xyz"},
		}.Encode()
		cipherJSON, _ := json.Marshal(cipher)
		player := `{"playabilityStatus":{"status":"OK"},` + playerDetails + `,"streamingData":{"adaptiveFormats":[{"mimeType":"audio/mp4","signatureCipher":` + string(cipherJSON) + `}]}}`
		h.Transport = transport(func(req *http.Request) (*http.Response, error) {
			if req.URL.Host != "music.youtube.com" {
				t.Fatalf("unexpected request %s", req.URL)
			}
			return reply(player)
		})
		var out resolved
		call(t, h, "provider.resolve", input, &out)
		if out.Track == nil || out.NoAudio == nil || !strings.Contains(out.NoAudio.Reason, "签名参数") {
			t.Fatalf("unexpected result %+v", out)
		}
	})

	t.Run("invalid audio url host", func(t *testing.T) {
		for _, raw := range []string{
			"https://rr1.googlevideo.com",
			"https://rr1.googlevideo.com/",
			"https://user@rr1.googlevideo.com/videoplayback",
			"https://rr1.googlevideo.com:8443/videoplayback",
			"https://.googlevideo.com/videoplayback",
			"https://rr1.googlevideo.com:/videoplayback",
			"http://rr1.googlevideo.com/videoplayback",
		} {
			u, err := url.Parse(raw)
			if err != nil {
				t.Fatal(err)
			}
			if validAudioURL(u) {
				t.Fatalf("accepted invalid url %q", raw)
			}
		}
		u, _ := url.Parse("https://rr1.googlevideo.com/videoplayback")
		if !validAudioURL(u) {
			t.Fatal("rejected valid url")
		}
	})

	t.Run("solver failure falls back to direct format", func(t *testing.T) {
		h := plugintest.New(t)
		call(t, h, "init", nil, nil)
		cipher := url.Values{
			"url": {"https://rr1.googlevideo.com/videoplayback?itag=141"},
			"sp":  {"sig"},
			"s":   {"xyz"},
		}.Encode()
		cipherJSON, _ := json.Marshal(cipher)
		direct := "https://rr1.googlevideo.com/videoplayback?itag=140"
		player := `{"playabilityStatus":{"status":"OK"},` + playerDetails + `,"streamingData":{"adaptiveFormats":[` +
			`{"mimeType":"audio/mp4","signatureCipher":` + string(cipherJSON) + `,"bitrate":256000},` +
			`{"mimeType":"audio/mp4","url":"` + direct + `","bitrate":64000}]}}`
		iframeRequests := 0
		h.Transport = transport(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Host {
			case "music.youtube.com":
				return reply(player)
			case "www.youtube.com":
				iframeRequests++
				return &http.Response{StatusCode: http.StatusInternalServerError}, nil
			}
			t.Fatalf("unexpected request %s", req.URL)
			return nil, nil
		})
		var out resolved
		call(t, h, "provider.resolve", input, &out)
		if out.NoAudio != nil || out.Track == nil || out.Track.AudioURL != direct || out.Track.BitRate != 64000 {
			t.Fatalf("unexpected fallback %+v", out)
		}
		if iframeRequests != 1 {
			t.Fatalf("iframe requests = %d", iframeRequests)
		}
	})

	t.Run("solver failure keeps metadata and reason", func(t *testing.T) {
		h := plugintest.New(t)
		call(t, h, "init", nil, nil)
		cipher := url.Values{
			"url": {"https://rr1.googlevideo.com/videoplayback?itag=140"},
			"sp":  {"sig"},
			"s":   {"xyz"},
		}.Encode()
		cipherJSON, _ := json.Marshal(cipher)
		player := `{"playabilityStatus":{"status":"OK"},` + playerDetails + `,"streamingData":{"adaptiveFormats":[{"mimeType":"audio/mp4","signatureCipher":` + string(cipherJSON) + `}]}}`
		h.Transport = transport(func(req *http.Request) (*http.Response, error) {
			if req.URL.Host == "music.youtube.com" {
				return reply(player)
			}
			return &http.Response{StatusCode: http.StatusInternalServerError}, nil
		})
		var out resolved
		call(t, h, "provider.resolve", input, &out)
		if out.Track == nil || out.Track.Title != "Song" || out.NoAudio == nil || !strings.Contains(out.NoAudio.Reason, "播放器脚本") {
			t.Fatalf("unexpected no audio %+v", out)
		}
		if strings.Contains(out.NoAudio.Reason, "HTTP 500") || len(h.Logs) != 1 || !strings.Contains(h.Logs[0].Message, "HTTP 500") {
			t.Fatalf("script diagnostics: %+v", h.Logs)
		}
	})
}

func TestSolverRateLimit(t *testing.T) {
	h := plugintest.New(t)
	call(t, h, "init", nil, nil)
	cipher := url.Values{
		"url": {"https://rr1.googlevideo.com/videoplayback?itag=140"},
		"sp":  {"sig"},
		"s":   {"xyz"},
	}.Encode()
	cipherJSON, err := json.Marshal(cipher)
	if err != nil {
		t.Fatal(err)
	}
	player := `{"playabilityStatus":{"status":"OK"},` + playerDetails + `,"streamingData":{"adaptiveFormats":[{"mimeType":"audio/mp4","signatureCipher":` + string(cipherJSON) + `}]}}`
	h.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "music.youtube.com" {
			return reply(player)
		}
		return &http.Response{StatusCode: http.StatusTooManyRequests}, nil
	})
	err = h.Call("provider.resolve", input, nil, nil)
	if e, ok := err.(*pluginsdk.Error); !ok || e.Code != pluginsdk.CodeRateLimited {
		t.Fatalf("unexpected solver rate limit error: %v", err)
	}
}

func TestSolverCacheAndBodyBounds(t *testing.T) {
	if _, _, ok := decodeSolverCache([]byte("solver1:\nvar x=1;")); ok {
		t.Fatal("accepted empty cache version")
	}
	if _, _, ok := decodeSolverCache([]byte("solver1:12345678\n")); ok {
		t.Fatal("accepted empty cache code")
	}
	huge := append([]byte("solver1:12345678\n"), make([]byte, maxReducedSolverBytes+1)...)
	if _, _, ok := decodeSolverCache(huge); ok {
		t.Fatal("accepted oversized cache code")
	}
	body, err := readLimitedBody(strings.NewReader("abcd"), 3, "test")
	if err == nil || body != nil {
		t.Fatalf("oversized body accepted: %q %v", body, err)
	}
	body, err = readLimitedBody(strings.NewReader("abc"), 3, "test")
	if err != nil || string(body) != "abc" {
		t.Fatalf("valid body rejected: %q %v", body, err)
	}
}

func TestSolverCacheCASConflict(t *testing.T) {
	h := plugintest.New(t)
	call(t, h, "init", nil, nil)
	cipher := url.Values{
		"url": {"https://rr1.googlevideo.com/videoplayback?itag=140"},
		"sp":  {"sig"},
		"s":   {"xyz"},
	}.Encode()
	cipherJSON, _ := json.Marshal(cipher)
	player := `{"playabilityStatus":{"status":"OK"},` + playerDetails + `,"streamingData":{"adaptiveFormats":[{"mimeType":"audio/mp4","signatureCipher":` + string(cipherJSON) + `}]}}`
	marker := []byte("solver1:99999999\nnewer-cache")
	baseRequests := 0
	h.Transport = transport(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.URL.Host == "music.youtube.com":
			return reply(player)
		case req.URL.Host == "www.youtube.com" && req.URL.Path == "/iframe_api":
			return reply(`var scriptUrl = 'https:\/\/www.youtube.com\/s\/player\/12345678\/www-widgetapi.js';`)
		case req.URL.Host == "www.youtube.com":
			baseRequests++
			h.KV["player_solver"] = append([]byte(nil), marker...)
			return reply(fakePlayerJS)
		}
		t.Fatalf("unexpected request %s", req.URL)
		return nil, nil
	})
	var out resolved
	call(t, h, "provider.resolve", input, &out)
	if out.NoAudio != nil || out.Track == nil || out.Track.AudioURL == "" {
		t.Fatalf("unexpected resolve %+v", out)
	}
	if got := string(h.KV["player_solver"]); got != string(marker) {
		t.Fatalf("CAS overwrote concurrent cache: %q", got)
	}
	if baseRequests != 1 {
		t.Fatalf("base requests = %d", baseRequests)
	}
}
