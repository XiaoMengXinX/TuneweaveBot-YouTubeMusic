package main

import (
	"bytes"
	"net/http"

	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk"
)

func (play *playback) probeAudio(rawURL, ext string) error {
	c := play.ctx
	if !c.CanProbeMedia {
		return nil
	}
	result, err := c.ProbeMedia(rawURL)
	if err != nil {
		return &audioDecodeError{reason: "YouTube音频服务器请求失败"}
	}
	switch result.Status {
	case http.StatusTooManyRequests:
		err = pluginsdk.Fail(pluginsdk.CodeRateLimited, "YouTube音频服务器限流")
	case http.StatusUnauthorized, http.StatusForbidden:
		err = &audioDecodeError{reason: "YouTube音频服务器拒绝访问"}
	case http.StatusOK, http.StatusPartialContent:
		if matchesAudioHeader(ext, result.Prefix) {
			return nil
		}
		return &audioDecodeError{reason: "YouTube音频文件格式无效"}
	default:
		return &audioDecodeError{reason: "YouTube音频服务器请求失败"}
	}
	if play.denied == nil {
		play.denied = make(map[string]bool)
	}
	play.denied[rawURL] = true
	return err
}

func matchesAudioHeader(ext string, b []byte) bool {
	switch ext {
	case "m4a":
		if len(b) < 12 || string(b[4:8]) != "ftyp" {
			return false
		}
		switch string(b[8:12]) {
		case "dash", "isom", "iso2", "iso5", "iso6", "mp41", "mp42", "M4A ":
			return true
		}
	case "webm":
		return bytes.HasPrefix(b, []byte{0x1a, 0x45, 0xdf, 0xa3}) && bytes.Contains(b, []byte("\x42\x82\x84webm"))
	case "mp3":
		return bytes.HasPrefix(b, []byte("ID3")) || (len(b) >= 2 && b[0] == 0xff && b[1]&0xe6 == 0xe2 && b[1]&0x18 != 0x08)
	}
	return false
}
