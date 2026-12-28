package main

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var invalidLink = errors.New("节点链接、协议参数或证书设置不受支持")

func decode64(text string) ([]byte, error) {
	text = strings.TrimPrefix(strings.TrimSpace(text), "\ufeff")
	encoding := base64.StdEncoding
	if strings.ContainsAny(text, "-_") {
		encoding = base64.URLEncoding
	}
	if !strings.HasSuffix(text, "=") {
		encoding = encoding.WithPadding(base64.NoPadding)
	}
	return encoding.Strict().DecodeString(text)
}

func clean(s string) bool {
	return utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

func normalizeUUID(s string) string {
	s = strings.ToLower(strings.ReplaceAll(s, "-", ""))
	if len(s) != 32 {
		return ""
	}
	if _, err := hex.DecodeString(s); err != nil {
		return ""
	}
	return strings.Join([]string{s[:8], s[8:12], s[12:16], s[16:20], s[20:]}, "-")
}

func setTLS(n object, sni, fp, alpn string) (object, error) {
	if !clean(sni) || !clean(alpn) {
		return nil, invalidLink
	}
	tls := object{"enabled": true, "server_name": sni}
	switch fp {
	case "":
	case "chrome", "firefox", "edge", "safari", "360", "qq", "ios", "android", "random", "randomized",
		"chrome_psk", "chrome_psk_shuffle", "chrome_padding_psk_shuffle", "chrome_pq", "chrome_pq_psk":
		tls["utls"] = object{"enabled": true, "fingerprint": fp}
	default:
		return nil, invalidLink
	}
	if alpn != "" {
		protocols := strings.Split(alpn, ",")
		for _, protocol := range protocols {
			if len(protocol) == 0 || len(protocol) > 255 {
				return nil, invalidLink
			}
		}
		tls["alpn"] = protocols
	}
	n["tls"] = tls
	return tls, nil
}

func setTransport(n object, network, host, path string) error {
	if !clean(host) || !clean(path) {
		return invalidLink
	}
	switch network {
	case "tcp":
	case "ws":
		if path == "" {
			path = "/"
		}
		n["transport"] = object{"type": "ws", "path": path, "headers": object{"Host": host}}
	case "grpc":
		n["transport"] = object{"type": "grpc", "service_name": strings.TrimPrefix(path, "/")}
	default:
		return invalidLink
	}
	return nil
}

func parseVMess(text string) (object, error) {
	data, err := decode64(text)
	if err != nil || !utf8.Valid(data) {
		return nil, invalidLink
	}
	var v struct {
		Ps, Add, ID, Net, Type, Host, Path, TLS, SNI, Scy, FP, ALPN string
		Port, Aid                                                   json.Number
		AllowInsecure, Insecure, SkipCertVerify                     any
	}
	if json.Unmarshal(data, &v) != nil || v.Add == "" || !clean(v.Add) || strings.ContainsAny(v.Add, " /@") {
		return nil, invalidLink
	}
	for _, flag := range []any{v.AllowInsecure, v.Insecure, v.SkipCertVerify} {
		switch flag {
		case nil, false, float64(0), "0", "false", "":
		default:
			return nil, invalidLink
		}
	}
	port, err := strconv.ParseUint(string(v.Port), 10, 16)
	id := normalizeUUID(v.ID)
	if err != nil || port == 0 || id == "" {
		return nil, invalidLink
	}
	if v.Aid == "" {
		v.Aid = "0"
	}
	aid, err := strconv.ParseUint(string(v.Aid), 10, 16)
	if err != nil || (v.Type != "" && v.Type != "none" && !(v.Net == "grpc" && v.Type == "gun")) {
		return nil, invalidLink
	}
	switch v.Scy {
	case "":
		v.Scy = "auto"
	case "auto", "aes-128-gcm", "chacha20-poly1305", "aes-128-cfb":
	case "none", "zero":
		if v.TLS != "tls" {
			return nil, invalidLink
		}
	default:
		return nil, invalidLink
	}
	n := object{"type": "vmess", "server": v.Add, "server_port": port, "uuid": id, "tag": v.Ps, "security": v.Scy, "alter_id": aid}
	if v.Net == "" {
		v.Net = "tcp"
	}
	if v.SNI == "" {
		v.SNI = v.Host
	}
	if v.SNI == "" {
		v.SNI = v.Add
	}
	if v.Host == "" {
		v.Host = v.SNI
	}
	switch v.TLS {
	case "tls":
		if _, err := setTLS(n, v.SNI, v.FP, v.ALPN); err != nil {
			return nil, err
		}
	case "", "none":
		if v.FP != "" || v.ALPN != "" {
			return nil, invalidLink
		}
	default:
		return nil, invalidLink
	}
	return n, setTransport(n, v.Net, v.Host, v.Path)
}

func parseURI(line string) (object, error) {
	u, err := url.Parse(line)
	if err != nil || u.Hostname() == "" || u.User.Username() == "" || (u.Path != "" && u.Path != "/") {
		return nil, invalidLink
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || port == 0 {
		return nil, invalidLink
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return nil, invalidLink
	}
	for _, values := range q {
		if len(values) != 1 || !clean(values[0]) {
			return nil, invalidLink
		}
	}
	take := func(key string) string {
		value := q.Get(key)
		q.Del(key)
		return value
	}
	auth, err := url.PathUnescape(u.User.String())
	if err != nil || !clean(auth) {
		return nil, invalidLink
	}
	host := strings.ToLower(u.Hostname())
	sni := take("sni")
	if sni == "" {
		sni = host
	}
	n := object{"tag": u.Fragment, "server": host, "server_port": port}
	switch u.Scheme {
	case "hy2", "hysteria2":
		if q.Has("insecure") {
			if v := strings.ToLower(take("insecure")); v != "0" && v != "false" {
				return nil, invalidLink
			}
		}
		if _, err := setTLS(n, sni, "", take("alpn")); err != nil {
			return nil, err
		}
		n["type"], n["password"] = "hysteria2", auth
		n["domain_resolver"] = object{"server": "domestic", "strategy": "ipv4_only", "timeout": "4s"}
	case "vless":
		id := normalizeUUID(auth)
		if id == "" || (q.Has("encryption") && take("encryption") != "none") {
			return nil, invalidLink
		}
		n["type"], n["uuid"] = "vless", id
		network, security, flow := take("type"), take("security"), take("flow")
		if network == "" {
			network = "tcp"
		}
		fp := take("fp")
		if security == "reality" && fp == "" {
			fp = "chrome"
		}
		tls, err := setTLS(n, sni, fp, take("alpn"))
		if err != nil {
			return nil, err
		}
		switch security {
		case "reality":
			if network != "tcp" && network != "grpc" {
				return nil, invalidLink
			}
			key, err := base64.RawURLEncoding.Strict().DecodeString(take("pbk"))
			if err != nil || len(key) != 32 {
				return nil, invalidLink
			}
			sid := take("sid")
			if _, err := hex.DecodeString(sid); err != nil || len(sid) > 16 {
				return nil, invalidLink
			}
			if spx := take("spx"); spx != "" && spx != "/" {
				return nil, invalidLink
			}
			tls["reality"] = object{"enabled": true, "public_key": base64.RawURLEncoding.EncodeToString(key), "short_id": sid}
		case "tls":
			if network != "ws" && network != "grpc" {
				return nil, invalidLink
			}
		default:
			return nil, invalidLink
		}
		if flow != "" {
			if network != "tcp" || flow != "xtls-rprx-vision" {
				return nil, invalidLink
			}
			n["flow"] = flow
		}
		var path, header string
		switch network {
		case "ws":
			path, header = take("path"), take("host")
			if header == "" {
				header = sni
			}
		case "grpc":
			if mode := take("mode"); mode != "" && mode != "gun" {
				return nil, invalidLink
			}
			if authority := take("authority"); authority != "" && authority != sni {
				return nil, invalidLink
			}
			path = take("serviceName")
		case "tcp":
			if h := take("headerType"); h != "" && h != "none" {
				return nil, invalidLink
			}
		}
		if err := setTransport(n, network, header, path); err != nil {
			return nil, err
		}
	default:
		return nil, invalidLink
	}
	if len(q) != 0 {
		return nil, invalidLink
	}
	return n, nil
}

func parseLink(line string, index int) (object, error) {
	if len(line) > 8192 || !clean(line) {
		return nil, invalidLink
	}
	var n object
	var err error
	if text, ok := strings.CutPrefix(line, "vmess://"); ok {
		n, err = parseVMess(text)
	} else {
		n, err = parseURI(line)
	}
	if err != nil {
		return nil, err
	}
	name := strings.Join(strings.Fields(n["tag"].(string)), " ")
	if !clean(name) {
		return nil, invalidLink
	}
	if name == "" {
		name = fmt.Sprintf("node-%d", index)
	}
	n["tag"] = name
	return n, nil
}
