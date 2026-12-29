package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func rule(kind, value, outbound string, enabled bool) customRule {
	return customRule{kind, value, outbound, &enabled}
}

func testRules() []customRule {
	return []customRule{
		rule("ipv4_cidr", "91.108.4.0/24", "direct", true),
		rule("domain_suffix", " EXAMPLE.COM. ", "PROXY", true),
		rule("ipv4", "91.108.4.1", "PROXY", true),
		rule("domain_suffix", "cdn.example.com", "direct", true),
		rule("domain", "one.cdn.example.com", "PROXY", true),
		rule("domain", "disabled.test", "direct", false),
	}
}

func ruleConfig(trial, telegram bool) object {
	groups := []string{"ai", "gfw"}
	routes := []any{object{"inbound": "dns-in", "action": "hijack-dns"}}
	local := "domestic"
	var queries []any
	if trial {
		if telegram {
			routes = append(routes, object{"action": "route", "ip_cidr": []string{"91.108.4.0/22"}, "outbound": "PROXY"})
		}
		routes = append(routes, object{"inbound": "tcp-in", "action": "sniff", "sniffer": []string{"tls", "http"}})
		local = "local-dns"
		queries = append(queries, object{"domain_suffix": []string{"local", "lan"}, "action": "route", "server": local})
	}
	return object{
		"route": object{"final": "direct", "rules": append(routes, object{"rule_set": groups, "action": "route", "outbound": "PROXY"})},
		"dns":   object{"final": local, "rules": append(queries, object{"rule_set": groups, "action": "route", "server": "remote"})},
	}
}

func TestRulesCompile(t *testing.T) {
	items := testRules()
	if err := normalizeRules(items); err != nil || items[1].Value != "example.com" {
		t.Fatal(items, err)
	}
	for _, mode := range []string{"panel", "legacy", "trial"} {
		trial := mode != "panel"
		cfg := ruleConfig(trial, mode == "trial")
		base := encode(cfg)
		if err := replaceRules(cfg, trial, nil, items); err != nil {
			t.Fatal(mode, err)
		}
		first := encode(cfg)
		if err := replaceRules(cfg, trial, items, items); err != nil || !bytes.Equal(first, encode(cfg)) {
			t.Fatal("not idempotent", mode, err)
		}
		routes := cfg["route"].(object)["rules"].([]any)
		dns := cfg["dns"].(object)["rules"].([]any)
		if routes[0].(object)["action"] != "hijack-dns" || bytes.Contains(first, []byte("disabled.test")) {
			t.Fatal(string(first))
		}
		routes = routes[1:]
		if trial {
			if routes[0].(object)["action"] != "sniff" || dns[0].(object)["server"] != "local-dns" {
				t.Fatal("lost system rules")
			}
			routes, dns = routes[1:], dns[1:]
		}
		for i, value := range []string{"one.cdn.example.com", "cdn.example.com", "example.com", "91.108.4.1/32", "91.108.4.0/24"} {
			if !bytes.Contains(encode(routes[i]), encode(value)) {
				t.Fatal("priority", string(first))
			}
		}
		if len(dns) != 4 || dns[0].(object)["server"] != "remote" || dns[1].(object)["server"] != cfg["dns"].(object)["final"] || dns[2].(object)["server"] != "remote" {
			t.Fatal("DNS order", string(first))
		}
		if mode == "trial" && !bytes.Contains(encode(routes[5]), encode("91.108.4.0/22")) {
			t.Fatal("Telegram rule lost")
		}
		for _, change := range []struct{ old, next []customRule }{{items, items[:1]}, {items[:1], items[5:]}, {items[5:], nil}} {
			if err := replaceRules(cfg, trial, change.old, change.next); err != nil {
				t.Fatal(err)
			}
		}
		if !bytes.Equal(base, encode(cfg)) {
			t.Fatal("clear did not restore baseline")
		}
		if replaceRules(cfg, trial, items, nil) == nil {
			t.Fatal("accepted mismatching previous rules")
		}
	}
}

func TestRulesValidation(t *testing.T) {
	for kind, invalid := range map[string][]string{
		"domain":        {"*.test", "a..test", "a-.test", "https://example.com", "1.2.3.4", "a.lan", "a.local", "foo.ip6.arpa", "www.baidu.com", strings.Repeat("a", 64) + ".test"},
		"domain_suffix": {"baidu.com", "com", "in-addr.arpa", "example.com"},
		"ipv4":          {"127.0.0.1", "192.168.1.1", "::1", "91.108.4.1", "1.1.1.1/32"},
		"ipv4_cidr":     {"91.108.4.1/32", "1.2.3.4/24", "8.0.0.0/6", "::/0", "0.0.0.0/0"},
		"other":         {"test.test"},
	} {
		for _, value := range invalid {
			if normalizeRules(append(testRules(), rule(kind, value, "direct", false))) == nil {
				t.Fatal(kind, value)
			}
		}
	}
	if normalizeRules(make([]customRule, 257)) == nil {
		t.Fatal("too many rules")
	}
}

func TestRulesAPI(t *testing.T) {
	m := fixture(t)
	const path = "/crproxy/rules"
	for _, name := range []string{"panel", "trial"} {
		file := m.active() + "/" + name + ".json"
		var cfg object
		if err := readJSON(file, &cfg); err != nil {
			t.Fatal(err)
		}
		for key, value := range ruleConfig(name == "trial", true) {
			cfg[key] = value
		}
		if err := atomicWrite(file, encode(cfg)); err != nil {
			t.Fatal(err)
		}
	}
	if got := managerRequest(m, path, nil); got.Code != 200 || !strings.Contains(got.Body.String(), `"items":[]`) {
		t.Fatal(got.Body.String())
	}
	for _, invalid := range []object{
		{"items": testRules()}, {"revision": "initial"}, {"revision": "initial", "items": nil},
		{"revision": "initial", "items": []any{object{"type": "domain", "value": "example.org", "outbound": "PROXY"}}},
		{"action": "delete"},
		{"revision": "initial", "items": append(testRules(), rule("ipv4", "bad", "PROXY", true))},
	} {
		if managerRequest(m, path, invalid).Code != 400 || m.busy() || exists(m.home+"/next") {
			t.Fatal(invalid)
		}
	}
	if managerRequest(m, path, strings.Repeat("x", 96<<10)).Code != 413 {
		t.Fatal("request limit")
	}
	if managerRequest(m, "/crproxy/unknown", nil).Code != 404 {
		t.Fatal("unknown path")
	}
	for _, bad := range []string{"origin", "host", "type"} {
		req := httptest.NewRequest("POST", "http://"+m.host+path, nil)
		req.Header.Set("Origin", "http://"+m.host)
		req.Header.Set("Content-Type", "application/json")
		switch bad {
		case "origin":
			req.Header.Del("Origin")
		case "host":
			req.Host = "other"
		case "type":
			req.Header.Del("Content-Type")
		}
		w := httptest.NewRecorder()
		m.ServeHTTP(w, req)
		if w.Code != 403 {
			t.Fatal(bad)
		}
	}
	change := object{"revision": "initial", "items": testRules()}
	m.trial = true
	if managerRequest(m, path, change).Code != 409 {
		t.Fatal("trial")
	}
	m.trial = false
	w := managerRequest(m, path, change)
	var target struct{ Revision string }
	if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &target) != nil || api(m, command{}).Code != 409 {
		t.Fatal(w.Body.String())
	}
	apply(t, m, target.Revision, true)
	if managerRequest(m, path, change).Code != 409 {
		t.Fatal("stale revision")
	}
	change["revision"] = target.Revision
	if managerRequest(m, path, change).Code != 200 || m.busy() {
		t.Fatal("unchanged rules")
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, base64.StdEncoding.EncodeToString([]byte(hy2)))
	}))
	defer server.Close()
	m.transport = server.Client().Transport
	rev, err := m.update(command{Action: "save", Name: "test", URL: server.URL + "?secret"}, "")
	if err != nil {
		t.Fatal(err)
	}
	apply(t, m, rev, true)
	db, _, _ := m.state()
	panel, _, nodes, err := m.configs(db)
	if err != nil || len(db.Rules) != 6 || len(nodes) != 2 || !bytes.Contains(encode(panel["dns"]), []byte("example.com")) {
		t.Fatal("subscription lost rules")
	}
	if strings.Contains(managerRequest(m, path, nil).Body.String(), "secret") {
		t.Fatal("leaked subscription URL")
	}
	for _, commit := range []bool{false, true} {
		next, err := m.saveRules(rev, []customRule{})
		if err != nil {
			t.Fatal(err)
		}
		apply(t, m, next, commit)
		after, stats, err := m.state()
		if err != nil || (len(after.Rules) == 0) != commit || stats[db.Sources[0].ID].Success == 0 {
			t.Fatal("wrong rollback or subscription result")
		}
		_, _, updated, err := m.configs(after)
		if err != nil || !bytes.Equal(encode(nodes), encode(updated)) || !bytes.Equal(encode(db.Sources), encode(after.Sources)) {
			t.Fatal("rule changes affected nodes")
		}
	}
	m.slot = ""
	if managerRequest(m, path, nil).Code != 404 {
		t.Fatal("legacy layout")
	}
}
