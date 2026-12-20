package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"slices"

	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk"
)

var errSessionChanged = errors.New("检查期间YouTube Music会话已更新")

func sessionResult(swapped bool, err error) error {
	if err == nil && !swapped {
		return errSessionChanged
	}
	return err
}

type cookieSnapshot struct {
	cookies cookieSet
	source  string
	raw     []byte // CAS使用请求发出前的原始KV值，nil表示尚未写入。
	marker  []byte
}

func (p *provider) cookieSnapshot() (cookieSnapshot, error) {
	raw, found, err := p.host.KVGet("cookie")
	if err != nil {
		return cookieSnapshot{}, err
	}
	s := cookieSnapshot{source: p.initialCredential}
	if found {
		s.raw = raw
		s.source = string(raw)
	}
	s.cookies = parseCookies(s.source)
	if len(s.cookies) != 0 {
		s.marker, _, err = p.host.KVGet("expired")
	}
	return s, err
}

func (s cookieSnapshot) digest() []byte {
	sum := sha256.Sum256([]byte(s.source))
	return sum[:]
}

func (s cookieSnapshot) expired() bool {
	return len(s.marker) != 0 && bytes.Equal(s.marker, s.digest())
}

func (s cookieSnapshot) expire(c *pluginsdk.Context) error {
	return s.save(c, s.raw, s.digest())
}

func (s cookieSnapshot) renew(c *pluginsdk.Context, updated cookieSet) error {
	value := s.raw
	if !slices.Equal(updated, s.cookies) {
		value = []byte(updated.credential())
	}
	return s.save(c, value, nil)
}

func (s cookieSnapshot) save(c *pluginsdk.Context, value, marker []byte) error {
	if c.CanBatchKV {
		return sessionResult(c.KVCompareAndSwapMany(map[string]pluginsdk.KVChange{
			"cookie":  {Old: s.raw, Value: value},
			"expired": {Old: s.marker, Value: marker},
		}))
	}
	// 老宿主只有单键CAS。先复核过期标记，再按请求快照提交。
	current, _, err := c.KVGet("expired")
	if err != nil || !bytes.Equal(current, s.marker) {
		return sessionResult(false, err)
	}
	if value != nil {
		ok, err := c.KVCompareAndSwap("cookie", s.raw, value)
		if err != nil || !ok {
			return sessionResult(ok, err)
		}
	} else if _, found, err := c.KVGet("cookie"); err != nil || found {
		return sessionResult(false, err)
	}
	if marker != nil {
		return sessionResult(c.KVCompareAndSwap("expired", s.marker, marker))
	}
	if s.marker != nil {
		return c.KVDelete("expired")
	}
	return nil
}
