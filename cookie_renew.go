package main

import "net/http"

const cookieRenewAttempts = 4

func (p *provider) mergeResponseCookies(requestPath string, response *http.Response) {
	for attempt := 0; attempt < cookieRenewAttempts; attempt++ {
		old, found, err := p.host.KVGet("cookie")
		if err != nil {
			return
		}
		base := p.cookie
		if found {
			base = cleanCookie(string(old))
		}
		updated, changed := mergeSetCookies(base, response, requestPath)
		if !changed || !validCookieHeader(updated) {
			return
		}
		var oldValue []byte
		if found {
			oldValue = old
		}
		ok, err := p.host.KVCompareAndSwap("cookie", oldValue, []byte(updated))
		if err != nil {
			return
		}
		if ok {
			p.cookie = updated
			_ = p.host.KVDelete("expired")
			return
		}
	}
}
