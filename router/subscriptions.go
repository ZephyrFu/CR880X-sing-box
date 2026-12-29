package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

type object = map[string]any

const maxSubscription = 512 << 10
const maxNodes = 128

var tooLarge = errors.New("订阅内容超过 512 KiB")

type subscription struct {
	ID, Name, URL string
	Hours         int
	Tags          []string
}

type customRule struct {
	Type     string `json:"type"`
	Value    string `json:"value"`
	Outbound string `json:"outbound"`
	Enabled  *bool  `json:"enabled"`
}

type catalog struct {
	Revision string
	Reserved []string
	Sources  []subscription
	Rules    []customRule `json:",omitempty"`
}

func assignTag(n object, used map[string]bool) string {
	name := n["tag"].(string)
	tag := name
	for i := 2; used[tag]; i++ {
		tag = fmt.Sprintf("%s (%d)", name, i)
	}
	used[tag] = true
	n["tag"] = tag
	return tag
}

func selector(nodes []object) object {
	tags := make([]string, len(nodes))
	preferred := ""
	for i, n := range nodes {
		tags[i] = n["tag"].(string)
		if preferred == "" && n["type"] == "vless" {
			preferred = tags[i]
		}
	}
	if preferred == "" {
		preferred = tags[0]
	}
	return object{"type": "selector", "tag": "PROXY", "outbounds": tags, "default": preferred}
}

func publicIP(ip netip.Addr) bool {
	return publicPrefix(netip.PrefixFrom(ip, 32))
}

func publicPrefix(p netip.Prefix) bool {
	if !p.IsValid() || !p.Addr().Is4() {
		return false
	}
	for _, block := range []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12",
		"192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "192.168.0.0/16", "198.18.0.0/15",
		"198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/3",
	} {
		if netip.MustParsePrefix(block).Overlaps(p) {
			return false
		}
	}
	return true
}

func publicDial(ctx context.Context, _, address string) (net.Conn, error) {
	// Check the actual destination after DNS resolution, not a separate lookup.
	dialer := net.Dialer{Control: func(_, addr string, _ syscall.RawConn) error {
		dest, err := netip.ParseAddrPort(addr)
		if err != nil || !publicIP(dest.Addr()) {
			return invalidLink
		}
		local, err := net.InterfaceAddrs()
		if err != nil {
			return err
		}
		for _, a := range local {
			if p, err := netip.ParsePrefix(a.String()); err == nil && p.Contains(dest.Addr()) {
				return invalidLink
			}
		}
		return nil
	}}
	return dialer.DialContext(ctx, "tcp4", address)
}

func downloadSubscription(address string, transport http.RoundTripper) (string, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || len(address) > 8192 {
		return "", errors.New("请输入有效的 HTTPS 订阅地址")
	}
	if transport == nil {
		transport = &http.Transport{DialContext: publicDial, MaxResponseHeaderBytes: 32 << 10, DisableKeepAlives: true}
	}
	client := http.Client{
		Transport:     transport,
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()
	response, err := client.Get(address)
	if err != nil {
		return "", errors.New("订阅下载失败，请检查网络、系统时间和证书")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("订阅下载失败（HTTP %d），请使用直达地址", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxSubscription+1))
	if err != nil {
		return "", errors.New("订阅读取失败")
	}
	if len(data) > maxSubscription {
		return "", tooLarge
	}
	return string(data), nil
}

func parseSource(input string, count int, transport http.RoundTripper) ([]object, int, error) {
	if len(input) > maxSubscription {
		return nil, 0, tooLarge
	}
	if strings.HasPrefix(input, "https://") || strings.HasPrefix(input, "http://") {
		text, err := downloadSubscription(input, transport)
		if err != nil {
			return nil, 0, err
		}
		input = text
	} else if strings.Contains(input, "://") {
		n, err := parseLink(input, count+1)
		if err != nil {
			return nil, 0, err
		}
		if count >= maxNodes {
			return nil, 0, errors.New("节点数量已达上限")
		}
		return []object{n}, 0, nil
	}
	data, err := decode64(input)
	if err != nil || !utf8.Valid(data) {
		return nil, 0, errors.New("不是有效的 Base64 订阅")
	}
	var nodes []object
	skipped := 0
	for line := range strings.SplitSeq(strings.TrimPrefix(string(data), "\ufeff"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		// Do not retain an entire decoded subscription through a single URL field.
		n, err := parseLink(strings.Clone(line), count+len(nodes)+1)
		if err != nil {
			skipped++
			continue
		}
		if count+len(nodes) >= maxNodes {
			return nil, 0, fmt.Errorf("合计超过 %d 个节点，本次订阅未导入", maxNodes)
		}
		nodes = append(nodes, n)
	}
	if len(nodes) == 0 {
		return nil, skipped, fmt.Errorf("订阅无可用节点，跳过 %d 条", skipped)
	}
	return nodes, skipped, nil
}

func randomHex(size int) string {
	b := make([]byte, size)
	rand.Read(b)
	return hex.EncodeToString(b)
}
