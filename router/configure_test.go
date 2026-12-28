package main

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testID = "11111111-2222-4333-8444-555555555555"
const vless = "vless://" + testID + "@example.org:443?encryption=none&"
const hy2 = "hy2://test%40pass@example.org:443?sni=example.org#%E8%8A%82%E7%82%B9"

func vmess(fields string) string {
	return "vmess://" + base64.RawStdEncoding.EncodeToString([]byte(`{"v":"2","ps":"test","add":"example.org","id":"`+testID+`",`+fields+`}`))
}

func TestLinks(t *testing.T) {
	pbk := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("x", 32)))
	reality := "security=reality&sni=example.org&pbk=" + pbk + "&sid=0a12&spx=%2F"
	for _, tc := range []struct {
		link, protocol, network string
		tls                     bool
	}{
		{hy2, "hysteria2", "", true},
		{vless + "type=ws&security=tls&path=%2Fa&host=ws.example.org", "vless", "ws", true},
		{vless + "type=tcp&flow=xtls-rprx-vision&" + reality, "vless", "", true},
		{vless + "type=grpc&mode=gun&serviceName=svc&security=tls", "vless", "grpc", true},
		{vless + "type=grpc&serviceName=svc&" + reality, "vless", "grpc", true},
		{vmess(`"port":"443","net":"tcp","aid":"0"`), "vmess", "", false},
		{vmess(`"port":443,"net":"ws","host":"ws.example.org","path":"/a","tls":"tls","aid":0`), "vmess", "ws", true},
		{vmess(`"port":443,"net":"grpc","type":"gun","path":"/svc","tls":"tls"`), "vmess", "grpc", true},
	} {
		n, err := parseLink(tc.link, 1)
		if err != nil || n["type"] != tc.protocol || (n["tls"] != nil) != tc.tls {
			t.Fatalf("failed %s %s: %v", tc.protocol, tc.network, err)
		}
		tr, _ := n["transport"].(object)
		if (tc.network == "" && tr != nil) || (tc.network != "" && tr["type"] != tc.network) {
			t.Fatal("transport mismatch")
		}
		if tc.network == "grpc" && tr["service_name"] != "svc" {
			t.Fatal("service name")
		}
		if tc.network == "ws" && (tr["path"] != "/a" || tr["headers"].(object)["Host"] != "ws.example.org") {
			t.Fatal("WS metadata")
		}
		if strings.Contains(tc.link, "security=reality") {
			tls := n["tls"].(object)
			if tls["reality"].(object)["public_key"] != pbk || tls["utls"].(object)["fingerprint"] != "chrome" {
				t.Fatal("Reality options")
			}
		}
	}
	for _, link := range []string{
		"hy2://test@example.org:443?insecure=1", "hy2://test@example.org:443?sni=x&sni=y",
		vless + "type=grpc&flow=xtls-rprx-vision&" + reality, vless + "type=grpc&mode=multi&security=tls",
		vless + "type=ws&security=none", vless + "type=ws&security=tls&allowInsecure=1", vless + "type=ws&" + reality,
		vless + "type=tcp&security=reality&pbk=x", vless + strings.Replace(reality, "sid=0a12", "sid=zzz", 1),
		vless + "type=tcp&" + reality + "&fp=unknown", vmess(`"port":443,"net":"kcp"`),
		vmess(`"port":443,"net":"ws","tls":"tls","allowInsecure":true`), vmess(`"port":443,"tls":"reality"`),
		vmess(`"port":0`), "vmess://invalid", "ss://x", "trojan://x",
	} {
		if _, err := parseLink(link, 1); err == nil {
			t.Error("invalid link accepted")
		}
	}
}

func TestSubscription(t *testing.T) {
	text := "\ufeff" + hy2 + "\r\n\nss://abc\nhttps://example.org/never-fetch\n" + vmess(`"port":443,"net":"ws"`) + "\r\n"
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		s := enc.EncodeToString([]byte(text))
		nodes, skipped, err := parseSource("\ufeff"+s[:20]+"\r\n"+s[20:], 1, nil)
		if err != nil || skipped != 2 || len(nodes) != 2 || nodes[0]["tag"] != "节点" || nodes[1]["type"] != "vmess" {
			t.Fatalf("mixed subscription: %d %d %v", len(nodes), skipped, err)
		}
	}
	pair := base64.StdEncoding.EncodeToString([]byte(hy2 + "\n" + hy2))
	for _, s := range []string{pair, "%%%", strings.Repeat("x", maxSubscription+1), "", base64.StdEncoding.EncodeToString([]byte("ss://x\n"))} {
		if ns, _, err := parseSource(s, maxNodes-1, nil); err == nil || len(ns) != 0 {
			t.Fatal("expected atomic rejection")
		}
	}
}

func TestHTTPS(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			fmt.Fprint(w, base64.StdEncoding.EncodeToString([]byte(hy2)))
		case "/redirect":
			http.Redirect(w, r, "/ok", 302)
		case "/large":
			fmt.Fprint(w, strings.Repeat("x", maxSubscription+1))
		default:
			http.Error(w, "private-response", 403)
		}
	}))
	defer srv.Close()
	tr := srv.Client().Transport
	if ns, _, err := parseSource(srv.URL+"/ok", 0, tr); err != nil || len(ns) != 1 {
		t.Fatalf("TLS import: %v", err)
	}
	for _, address := range []string{srv.URL + "/redirect", srv.URL + "/large", srv.URL + "/denied", "http://example.org", "https://user@example.org"} {
		_, _, err := parseSource(address+"?token=private-query", 0, tr)
		if err == nil || strings.Contains(err.Error(), "private-") {
			t.Fatal("unsafe subscription response")
		}
	}
	if _, _, err := parseSource(srv.URL+"/ok", 0, nil); err == nil {
		t.Fatal("untrusted cert accepted")
	}
}

func TestLongPaste(t *testing.T) {
	s := strings.Repeat("a", 8192)
	for _, input := range []string{s + "b\n", "base64\n" + s + "\nb\n\n"} {
		got, err := readInput(bufio.NewReader(strings.NewReader(input)))
		if err != nil || got != s+"b" {
			t.Fatalf("long line truncated: %d", len(got))
		}
	}
	r := bufio.NewReader(strings.NewReader(strings.Repeat("a", maxSubscription+1) + "\nnext\n"))
	if _, err := readInput(r); err != tooLarge {
		t.Fatal("limit not enforced")
	}
	if s, err := readInput(r); err != nil || s != "next" {
		t.Fatal("input not drained")
	}
}
