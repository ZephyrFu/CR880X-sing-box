package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func readInput(reader *bufio.Reader) (string, error) {
	var text strings.Builder
	var block, continued, overflow bool
	for {
		line, more, err := reader.ReadLine()
		if err != nil {
			return "", errors.New("读取终端失败")
		}
		if !block && !more && !continued && string(line) == "base64" {
			block = true
			fmt.Println("粘贴多行 Base64，空行结束本次订阅。")
			continue
		}
		overflow = overflow || text.Len()+len(line) > maxSubscription
		if !overflow {
			text.Write(line)
		}
		if !more && (!block || (!continued && len(line) == 0)) {
			if overflow {
				return "", tooLarge
			}
			return strings.TrimSpace(text.String()), nil
		}
		continued = more
	}
}

func readNodes(stateDB *catalog) ([]object, error) {
	state, err := unix.IoctlGetTermios(0, unix.TCGETS)
	if err != nil {
		return nil, errors.New("请在交互式 SSH 终端运行")
	}
	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(interrupt)
	restore := func() { unix.IoctlSetTermios(0, unix.TCSETSF, state) }
	defer restore()
	go func() {
		<-interrupt
		restore()
		os.Exit(1)
	}()
	// Linux canonical input silently truncates pasted subscriptions at 4095 bytes.
	mode := *state
	mode.Lflag &^= unix.ECHO | unix.ICANON
	mode.Iflag |= unix.ICRNL
	mode.Cc[unix.VMIN], mode.Cc[unix.VTIME] = 1, 0
	if unix.IoctlSetTermios(0, unix.TCSETS, &mode) != nil {
		return nil, errors.New("无法关闭终端回显")
	}
	reader := bufio.NewReader(os.Stdin)
	used := make(map[string]bool)
	for _, name := range stateDB.Reserved {
		used[name] = true
	}
	var nodes []object
	fmt.Println("HTTPS 默认只导入一次；如需保存地址并每 24 小时更新，请在地址前加 save 和空格。")
	fmt.Println("逐行输入节点、HTTPS 订阅地址或单行 Base64（不回显）。多行订阅先输入 base64，空行完成。")
	for {
		fmt.Printf("已导入 %d，继续输入：", len(nodes))
		s, err := readInput(reader)
		fmt.Println()
		if err == tooLarge {
			fmt.Fprintln(os.Stderr, err)
			continue
		}
		if err != nil {
			return nil, err
		}
		if s == "" {
			break
		}
		s, save := strings.CutPrefix(s, "save ")
		if save && !strings.HasPrefix(s, "https://") {
			fmt.Fprintln(os.Stderr, "仅能保存 HTTPS 订阅地址。")
			continue
		}
		batch, skipped, err := parseSource(s, len(nodes), nil)
		if err != nil {
			fmt.Fprintln(os.Stderr, err, "，请重新输入。")
			continue
		}
		var tags []string
		for _, n := range batch {
			tags = append(tags, assignTag(n, used))
		}
		nodes = append(nodes, batch...)
		if save {
			name := fmt.Sprintf("订阅 %d", len(stateDB.Sources)+1)
			stateDB.Sources = append(stateDB.Sources, subscription{ID: randomHex(12), Name: name, URL: s, Hours: 24, Tags: tags})
		}
		fmt.Printf("本次导入 %d 条，跳过 %d 条。\n", len(batch), skipped)
	}
	if len(nodes) == 0 {
		return nil, errors.New("未输入节点")
	}
	return append([]object{selector(nodes)}, nodes...), nil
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
	db := catalog{Reserved: t.Reserved, Revision: randomHex(12)}
	out, err := readNodes(&db)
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
		for _, n := range out {
			c["outbounds"] = append(c["outbounds"].([]any), n)
		}
		b, err := json.Marshal(c)
		if err != nil {
			return err
		}
		files[name] = string(b)
	}
	meta, err := json.Marshal(db)
	if err != nil {
		return err
	}
	files["subscriptions.json"] = string(meta)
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
