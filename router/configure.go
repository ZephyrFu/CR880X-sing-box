package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"golang.org/x/term"
)

type object = map[string]any

func parseLink(line string, index int) (object, error) {
	invalid := errors.New("仅支持 HY2 或 VLESS WS+TLS，请检查地址、参数及证书设置")
	u, err := url.Parse(line)
	if err != nil || u.Hostname() == "" || u.User.Username() == "" || (u.Path != "" && u.Path != "/") {
		return nil, invalid
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || port == 0 {
		return nil, invalid
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return nil, invalid
	}
	for _, values := range q {
		if len(values) != 1 || !utf8.ValidString(values[0]) || strings.IndexFunc(values[0], unicode.IsControl) >= 0 {
			return nil, invalid
		}
	}
	take := func(key, fallback string) string {
		value := q.Get(key)
		q.Del(key)
		if value == "" {
			return fallback
		}
		return value
	}
	auth, err := url.PathUnescape(u.User.String())
	if err != nil || !utf8.ValidString(auth) || !utf8.ValidString(u.Fragment) {
		return nil, invalid
	}
	name := strings.Join(strings.Fields(u.Fragment), " ")
	if name == "" {
		name = fmt.Sprintf("node-%d", index)
	}
	host := strings.ToLower(u.Hostname())
	sni := take("sni", host)
	n := object{"tag": name, "server": host, "server_port": port, "tls": object{"enabled": true, "server_name": sni}}
	switch u.Scheme {
	case "hy2", "hysteria2":
		if q.Has("insecure") && q.Get("insecure") == "" {
			return nil, invalid
		}
		if v := strings.ToLower(take("insecure", "0")); v != "0" && v != "false" {
			return nil, invalid
		}
		n["type"], n["password"] = "hysteria2", auth
		n["domain_resolver"] = object{"server": "domestic", "strategy": "ipv4_only", "timeout": "4s"}
	case "vless":
		if take("type", "") != "ws" || take("security", "") != "tls" || (q.Has("encryption") && take("encryption", "") != "none") || take("flow", "") != "" {
			return nil, invalid
		}
		id := strings.ToLower(strings.ReplaceAll(auth, "-", ""))
		if _, err := hex.DecodeString(id); err != nil || len(id) != 32 {
			return nil, invalid
		}
		n["type"] = "vless"
		n["uuid"] = strings.Join([]string{id[:8], id[8:12], id[12:16], id[16:20], id[20:]}, "-")
		n["transport"] = object{"type": "ws", "path": take("path", "/"), "headers": object{"Host": take("host", sni)}}
	default:
		return nil, invalid
	}
	if len(q) != 0 {
		return nil, invalid
	}
	return n, nil
}

func readNodes(reserved []string) ([]any, error) {
	state, err := term.GetState(0)
	if err != nil {
		return nil, errors.New("请在交互式 SSH 终端运行")
	}
	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(interrupt)
	go func() {
		<-interrupt
		term.Restore(0, state)
		os.Exit(1)
	}()
	used := make(map[string]bool)
	for _, name := range reserved {
		used[name] = true
	}
	var nodes []any
	var tags []string
	preferred := ""
	fmt.Println("逐行粘贴节点链接（不回显），空行完成。")
	for {
		fmt.Printf("节点 %d: ", len(nodes)+1)
		line, err := term.ReadPassword(0)
		fmt.Println()
		if err != nil {
			return nil, errors.New("读取终端失败")
		}
		s := strings.TrimSpace(string(line))
		if s == "" {
			break
		}
		n, err := parseLink(s, len(nodes)+1)
		if err != nil {
			fmt.Fprintln(os.Stderr, err, "，请重新输入。")
			continue
		}
		name := n["tag"].(string)
		tag := name
		for i := 2; used[tag]; i++ {
			tag = fmt.Sprintf("%s (%d)", name, i)
		}
		used[tag] = true
		n["tag"] = tag
		tags = append(tags, tag)
		nodes = append(nodes, n)
		if preferred == "" && n["type"] == "vless" {
			preferred = tag
		}
	}
	if len(tags) == 0 {
		return nil, errors.New("未输入节点")
	}
	if preferred == "" {
		preferred = tags[0]
	}
	return append([]any{object{"type": "selector", "tag": "PROXY", "outbounds": tags, "default": preferred}}, nodes...), nil
}

func randomHex(size int) string {
	b := make([]byte, size)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func privateLAN(p netip.Prefix) bool {
	for _, block := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"} {
		network := netip.MustParsePrefix(block)
		if network.Contains(p.Addr()) && p.Bits() >= network.Bits() {
			return true
		}
	}
	return false
}

func configure(cidr string) error {
	p, err := netip.ParsePrefix(cidr)
	if err != nil || !privateLAN(p) || p.Bits() > 30 || p.Addr() == p.Masked().Addr() || !p.Contains(p.Addr().Next()) {
		return errors.New("主 LAN 不是有效私网 IPv4 网段")
	}
	var t struct {
		Reserved     []string
		Panel, Trial object
	}
	data, err := os.ReadFile("templates.json")
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, &t); err != nil {
		return err
	}
	out, err := readNodes(t.Reserved)
	if err != nil {
		return err
	}
	lan := p.Addr().String()
	secret := randomHex(32)
	files := map[string]string{"lan": cidr + "\n", "owner": randomHex(16), "key": secret + "\n"}
	for name, c := range map[string]object{"panel.json": t.Panel, "trial.json": t.Trial} {
		api := c["experimental"].(object)["clash_api"].(object)
		api["external_controller"] = lan + ":19090"
		api["access_control_allow_origin"] = []string{"http://" + lan + ":19090"}
		api["secret"] = secret
		for _, in := range c["inbounds"].([]any) {
			in.(object)["listen"] = lan
		}
		c["outbounds"] = append(c["outbounds"].([]any), out...)
		b, err := json.Marshal(c)
		if err != nil {
			return err
		}
		files[name] = string(b)
	}
	for name, contents := range files {
		if err := os.WriteFile(name, []byte(contents), 0600); err != nil {
			return err
		}
	}
	return nil
}

func main() {
	if len(os.Args) != 2 {
		os.Exit(2)
	}
	if err := configure(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
