package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"

	"github.com/dop251/goja"

	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk"
)

const solverCacheKey = "player_solver"
const solverCachePrefix = "solver1:"

var playerVersionPattern = regexp.MustCompile(`player\\?/([0-9a-fA-F]{8})\\?/`)

type jsSolver struct {
	program *goja.Program
	vm      *goja.Runtime
	sigMemo map[string]string
	nMemo   map[string]string
}

func newJSSolver(code string) (*jsSolver, error) {
	program, err := goja.Compile("youtube-player-solver.js", code, false)
	if err != nil {
		return nil, err
	}
	return &jsSolver{program: program, sigMemo: map[string]string{}, nMemo: map[string]string{}}, nil
}

const playerRuntimeSetup = `(function(){
var g=globalThis;
if(typeof g.XMLHttpRequest==="undefined")g.XMLHttpRequest={prototype:{}};
if(typeof g.document==="undefined")g.document=Object.create(null);
if(typeof g.navigator==="undefined")g.navigator=Object.create(null);
if(typeof g.self==="undefined")g.self=g;
if(typeof g.window==="undefined")g.window=g;
g.location={hash:"",host:"www.youtube.com",hostname:"www.youtube.com",href:"https://www.youtube.com/watch?v=yt-dlp-wins",origin:"https://www.youtube.com",password:"",pathname:"/watch",port:"",protocol:"https:",search:"?v=yt-dlp-wins",username:""};
})();`

func (s *jsSolver) init() error {
	if s.vm != nil {
		return nil
	}
	vm := goja.New()
	if _, err := vm.RunString(playerRuntimeSetup); err != nil {
		return fmt.Errorf("初始化播放器运行环境失败: %w", err)
	}
	if _, err := vm.RunProgram(s.program); err != nil {
		return fmt.Errorf("执行播放器求解代码失败: %w", err)
	}
	s.vm = vm
	return nil
}

func (s *jsSolver) solve(kind, input string) (string, error) {
	if err := s.init(); err != nil {
		return "", err
	}
	ym := s.vm.Get("__YM")
	if ym == nil || goja.IsUndefined(ym) || goja.IsNull(ym) {
		return "", errors.New("播放器求解入口不可用")
	}
	obj := ym.ToObject(s.vm)
	solve, ok := goja.AssertFunction(obj.Get("solve"))
	if !ok {
		return "", errors.New("播放器求解入口不可调用")
	}
	value, err := solve(obj, s.vm.ToValue(kind), s.vm.ToValue(input))
	if err != nil {
		return "", err
	}
	if value == nil || goja.IsUndefined(value) || goja.IsNull(value) {
		return "", nil
	}
	return value.String(), nil
}

func (s *jsSolver) Signature(encrypted string) (string, error) {
	if value, ok := s.sigMemo[encrypted]; ok {
		return value, nil
	}
	value, err := s.solve("sig", encrypted)
	if err != nil {
		return "", err
	}
	if value == "" {
		return "", errors.New("未计算出音频签名")
	}
	s.sigMemo[encrypted] = value
	return value, nil
}

func (s *jsSolver) N(challenge string) (string, error) {
	if value, ok := s.nMemo[challenge]; ok {
		return value, nil
	}
	value, err := s.solve("n", challenge)
	if err != nil {
		return "", err
	}
	if value == "" {
		return "", errors.New("未计算出 n 参数")
	}
	s.nMemo[challenge] = value
	return value, nil
}

func encodeSolverCache(version string, code []byte) []byte {
	head := solverCachePrefix + version + "\n"
	out := make([]byte, 0, len(head)+len(code))
	out = append(out, head...)
	out = append(out, code...)
	return out
}

func decodeSolverCache(raw []byte) (string, []byte, bool) {
	head, code, ok := bytes.Cut(raw, []byte("\n"))
	if !ok || !bytes.HasPrefix(head, []byte(solverCachePrefix)) {
		return "", nil, false
	}
	return string(head[len(solverCachePrefix):]), code, true
}

func scriptHTTPError(status int) error {
	if status == http.StatusTooManyRequests {
		return pluginsdk.Fail(pluginsdk.CodeRateLimited, "YouTube播放器脚本请求过于频繁")
	}
	return fmt.Errorf("YouTube播放器脚本请求失败（HTTP %d）", status)
}

func (p *provider) playerVersion() (string, error) {
	resp, err := p.client.Get("https://www.youtube.com/iframe_api")
	if err != nil {
		return "", fmt.Errorf("YouTube播放器版本请求失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", scriptHTTPError(resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("YouTube播放器版本读取失败")
	}
	match := playerVersionPattern.FindSubmatch(body)
	if len(match) < 2 {
		return "", fmt.Errorf("YouTube播放器版本无法识别")
	}
	return string(match[1]), nil
}

func (p *provider) playerScript(version string) ([]byte, error) {
	url := "https://www.youtube.com/s/player/" + version + "/player_ias.vflset/en_US/base.js"
	resp, err := p.client.Get(url)
	if err != nil {
		return nil, fmt.Errorf("YouTube播放器脚本请求失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, scriptHTTPError(resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("YouTube播放器脚本读取失败")
	}
	return body, nil
}

func (p *provider) loadJSSolver(c *pluginsdk.Context) (*jsSolver, error) {
	version, err := p.playerVersion()
	if err != nil {
		return nil, err
	}
	if c != nil {
		raw, found, err := c.KVGet(solverCacheKey)
		if err != nil {
			c.Log(pluginsdk.LevelWarn, "读取YouTube Music播放器求解缓存失败")
		} else if found {
			if cachedVersion, code, ok := decodeSolverCache(raw); ok && cachedVersion == version {
				if solver, err := newJSSolver(string(code)); err == nil && solver.init() == nil {
					return solver, nil
				}
			}
		}
	}
	script, err := p.playerScript(version)
	if err != nil {
		return nil, err
	}
	reduced, err := extractPlayerSolver(script)
	if err != nil {
		return nil, fmt.Errorf("YouTube音乐播放器脚本解析失败: %w", err)
	}
	solver, err := newJSSolver(string(reduced))
	if err != nil {
		return nil, fmt.Errorf("YouTube音乐播放器求解代码无效: %w", err)
	}
	if err := solver.init(); err != nil {
		return nil, fmt.Errorf("YouTube音乐播放器求解代码执行失败: %w", err)
	}
	if c != nil {
		if err := c.KVSet(solverCacheKey, encodeSolverCache(version, reduced)); err != nil {
			c.Log(pluginsdk.LevelWarn, "保存YouTube Music播放器求解缓存失败")
		}
	}
	return solver, nil
}
