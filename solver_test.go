package main

import (
	"encoding/json"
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
	call(t, h, "init", nil, nil)
	h.KV["player_solver"] = []byte("solver1:12345678\ninvalid")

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
	h.Transport = transport(func(req *http.Request) (*http.Response, error) {
		key := req.Method + " " + req.URL.Host + req.URL.Path
		requests[key]++
		switch {
		case req.URL.Host == "music.youtube.com" && req.URL.Path == "/youtubei/v1/player":
			return reply(player)
		case req.URL.Host == "www.youtube.com" && req.URL.Path == "/iframe_api":
			return reply(`var scriptUrl = 'https:\/\/www.youtube.com\/s\/player\/12345678\/www-widgetapi.js';`)
		case req.URL.Host == "www.youtube.com" && strings.Contains(req.URL.Path, "/s/player/12345678/"):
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
