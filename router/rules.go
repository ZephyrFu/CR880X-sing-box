package main

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strings"
)

var errConflict = errors.New("配置已更新，请重新加载后再保存")
var domainLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func validDomain(name string, suffix bool) bool {
	if len(name) > 253 || !strings.Contains(name, ".") {
		return false
	}
	for label := range strings.SplitSeq(name, ".") {
		if !domainLabel.MatchString(label) {
			return false
		}
	}
	tld := name[strings.LastIndexByte(name, '.')+1:]
	if strings.Trim(tld, "0123456789") == "" {
		return false
	}
	for _, local := range []string{"lan", "local", "localhost", "in-addr.arpa", "ip6.arpa"} {
		if name == local || strings.HasSuffix(name, "."+local) {
			return false
		}
	}
	const probe = "www.baidu.com"
	return name != probe && !(suffix && strings.HasSuffix(probe, "."+name))
}

func normalizeRules(items []customRule) error {
	if len(items) > 256 {
		return errors.New("自定义规则最多 256 条")
	}
	seen := make(map[string]int, len(items))
	for i := range items {
		r := &items[i]
		if r.Enabled == nil || (r.Outbound != "direct" && r.Outbound != "PROXY") {
			return fmt.Errorf("第 %d 条：请选择出站和启用状态", i+1)
		}
		r.Value = strings.TrimSpace(r.Value)
		var key string
		switch r.Type {
		case "domain", "domain_suffix":
			r.Value = strings.TrimSuffix(strings.ToLower(r.Value), ".")
			if !validDomain(r.Value, r.Type == "domain_suffix") {
				return fmt.Errorf("第 %d 条：域名格式无效或属于系统保留域名", i+1)
			}
			key = r.Type + ":" + r.Value
		case "ipv4", "ipv4_cidr":
			value := r.Value
			if r.Type == "ipv4" {
				value += "/32"
			}
			p, err := netip.ParsePrefix(value)
			if err != nil || p != p.Masked() || !publicPrefix(p) {
				return fmt.Errorf("第 %d 条：请填写公网 IPv4 或对齐的公网网段", i+1)
			}
			key = p.String()
			r.Value = key
			if r.Type == "ipv4" {
				r.Value = p.Addr().String()
			}
		default:
			return fmt.Errorf("第 %d 条：未知规则类型", i+1)
		}
		if n := seen[key]; n != 0 {
			return fmt.Errorf("第 %d 条与第 %d 条重复", i+1, n)
		}
		seen[key] = i + 1
	}
	return nil
}

type ruleGroup struct {
	field, outbound string
	specificity     int
}

type compiledRules struct {
	routes, dns []any
}

func compileRules(items []customRule, local string) compiledRules {
	groups := map[ruleGroup][]string{}
	for _, r := range items {
		if !*r.Enabled {
			continue
		}
		group := ruleGroup{field: r.Type, outbound: r.Outbound}
		switch r.Type {
		case "domain_suffix":
			group.specificity = strings.Count(r.Value, ".")
		case "ipv4", "ipv4_cidr":
			if r.Type == "ipv4" {
				r.Value += "/32"
			}
			group.field = "ip_cidr"
			group.specificity = netip.MustParsePrefix(r.Value).Bits()
		}
		groups[group] = append(groups[group], r.Value)
	}
	order := make([]ruleGroup, 0, len(groups))
	for group := range groups {
		order = append(order, group)
	}
	slices.SortFunc(order, func(a, b ruleGroup) int {
		return cmp.Or(cmp.Compare(a.field, b.field), cmp.Compare(b.specificity, a.specificity), cmp.Compare(a.outbound, b.outbound))
	})
	var out compiledRules
	for _, group := range order {
		values := groups[group]
		slices.Sort(values)
		out.routes = append(out.routes, object{group.field: values, "action": "route", "outbound": group.outbound})
		if group.field != "ip_cidr" {
			server := local
			if group.outbound == "PROXY" {
				server = "remote"
			}
			out.dns = append(out.dns, object{group.field: values, "action": "route", "server": server})
		}
	}
	return out
}

func (c compiledRules) layout(hijack, sniff, telegram, builtin any) []any {
	rules := []any{hijack}
	if sniff != nil && len(c.dns) != 0 {
		rules = append(rules, sniff)
	}
	rules = append(rules, c.routes...)
	if telegram != nil {
		rules = append(rules, telegram)
	}
	if sniff != nil && len(c.dns) == 0 {
		rules = append(rules, sniff)
	}
	return append(rules, builtin)
}

func replaceRules(cfg object, trial bool, previous, next []customRule) error {
	route, _ := cfg["route"].(object)
	dns, _ := cfg["dns"].(object)
	routes, _ := route["rules"].([]any)
	queries, _ := dns["rules"].([]any)
	local := "domestic"
	if trial {
		local = "local-dns"
	}
	old := compileRules(previous, local)
	if route["final"] != "direct" || dns["final"] != local || len(routes) < 2 || len(queries) < 1 {
		return errStorage
	}
	hijack, _ := routes[0].(object)
	builtin, _ := routes[len(routes)-1].(object)
	remote, _ := queries[len(queries)-1].(object)
	if hijack["action"] != "hijack-dns" || hijack["inbound"] != "dns-in" ||
		builtin["rule_set"] == nil || builtin["outbound"] != "PROXY" || builtin["action"] != "route" ||
		remote["rule_set"] == nil || remote["server"] != "remote" || remote["action"] != "route" {
		return errStorage
	}
	var sniff, telegram any
	var protected []any
	if trial {
		first, _ := queries[0].(object)
		if first["server"] != local || first["domain_suffix"] == nil || len(routes) < len(old.routes)+3 {
			return errStorage
		}
		protected = queries[:1:1]
		middle := routes[1 : len(routes)-1]
		if len(old.dns) > 0 {
			sniff, middle = middle[0], middle[1:]
		} else {
			sniff, middle = middle[len(middle)-1], middle[:len(middle)-1]
		}
		tcp, _ := sniff.(object)
		if tcp["action"] != "sniff" || tcp["inbound"] != "tcp-in" {
			return errStorage
		}
		if len(middle) == len(old.routes)+1 {
			ip, _ := middle[len(old.routes)].(object)
			if ip["ip_cidr"] == nil || ip["outbound"] != "PROXY" || ip["action"] != "route" {
				return errStorage
			}
			telegram = ip
		}
	}
	// Never remove rules unless the entire previous managed section still matches.
	if !bytes.Equal(encode(routes), encode(old.layout(hijack, sniff, telegram, builtin))) ||
		!bytes.Equal(encode(queries), encode(append(append(protected, old.dns...), remote))) {
		return errStorage
	}
	updated := compileRules(next, local)
	route["rules"] = updated.layout(hijack, sniff, telegram, builtin)
	dns["rules"] = append(append(protected, updated.dns...), remote)
	return nil
}

func (m *manager) saveRules(expected string, items []customRule) (revision string, err error) {
	if expected == "" || items == nil {
		return "", errors.New("缺少版本或规则列表")
	}
	if err = normalizeRules(items); err != nil {
		return "", err
	}
	if !m.lock() {
		return "", errBusy
	}
	defer func() {
		if revision == "" {
			os.Remove(m.run + "/lock")
		}
	}()
	db, stats, err := m.state()
	if err != nil {
		return "", err
	}
	if db.Revision != expected {
		return "", errConflict
	}
	if normalizeRules(db.Rules) != nil {
		return "", errStorage
	}
	if len(items) == 0 && len(db.Rules) == 0 || bytes.Equal(encode(items), encode(db.Rules)) {
		return "", nil
	}
	panel, trial, _, err := m.configs(db)
	if err != nil || replaceRules(panel, false, db.Rules, items) != nil || replaceRules(trial, true, db.Rules, items) != nil {
		return "", errStorage
	}
	db.Revision = randomHex(12)
	db.Rules = items
	if err = m.stage(db, panel, trial); err != nil {
		return "", err
	}
	// Settle subscription results against the old revision before switching slots.
	if len(stats) > 0 && atomicWrite(m.run+"/results", encode(stats)) != nil {
		return "", errStorage
	}
	return m.requestApply(db.Revision)
}
