package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T) *manager {
	t.Helper()
	m := &manager{home: t.TempDir(), run: t.TempDir(), slot: "a", host: "router:19090", validate: func([]byte) error { return nil }, selected: func() string { return "节点" }}
	if err := os.Mkdir(m.active(), 0700); err != nil {
		t.Fatal(err)
	}
	n, err := parseLink(hy2, 1)
	if err != nil {
		t.Fatal(err)
	}
	panel := object{"outbounds": []object{{"tag": "direct", "type": "direct"}, selector([]object{n}), n}}
	for name, v := range map[string]any{"panel.json": panel, "trial.json": panel, "subscriptions.json": catalog{Reserved: []string{"PROXY"}, Revision: "initial"}} {
		if err := atomicWrite(m.active()+"/"+name, encode(v)); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

func api(m *manager, c any) *httptest.ResponseRecorder {
	return managerRequest(m, "/crproxy/subscriptions", c)
}

func managerRequest(m *manager, path string, c any) *httptest.ResponseRecorder {
	method := "POST"
	if c == nil {
		method = "GET"
	}
	req := httptest.NewRequest(method, "http://"+m.host+path, bytes.NewReader(encode(c)))
	req.Header.Set("Origin", "http://"+m.host)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	m.ServeHTTP(w, req)
	return w
}

func apply(t *testing.T, m *manager, rev string, commit bool) {
	t.Helper()
	if rev == "" || !m.busy() {
		t.Fatal("no pending change")
	}
	if commit {
		b, err := os.ReadFile(m.home + "/next")
		if err != nil {
			t.Fatal(err)
		}
		m.slot = strings.TrimSpace(string(b))
		db, _, err := m.state()
		if err != nil || db.Revision != rev {
			t.Fatal("wrong revision")
		}
		for _, name := range []string{"panel.json", "trial.json", "subscriptions.json"} {
			f, err := os.Stat(m.active() + "/" + name)
			if err != nil || f.Mode().Perm() != 0600 {
				t.Fatal("permissions")
			}
		}
	}
	for _, p := range []string{"apply", "lock"} {
		if err := os.Remove(m.run + "/" + p); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSources(t *testing.T) {
	m := fixture(t)
	other := strings.Replace(hy2, "example.org:443", "other.example.org:443", 1)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		text := hy2 + "\n" + other + "\nss://unsupported"
		switch r.URL.Path {
		case "/bad":
			text = "ss://no"
		case "/replace":
			text = other
		case "/reverse":
			text = other + "\n" + hy2
		}
		fmt.Fprint(w, base64.StdEncoding.EncodeToString([]byte(text)))
	}))
	defer srv.Close()
	m.transport = srv.Client().Transport
	add := command{Action: "save", Name: "A", Hours: 24, URL: srv.URL + "?token=private"}
	response := api(m, add)
	var pending struct{ Revision string }
	if response.Code != 202 || json.Unmarshal(response.Body.Bytes(), &pending) != nil {
		t.Fatal(response.Body.String())
	}
	if api(m, add).Code != 409 {
		t.Fatal("pending lock")
	}
	apply(t, m, pending.Revision, true)
	db, stats, _ := m.state()
	s := db.Sources[0]
	add.ID = s.ID
	if !slices.Equal(s.Tags, []string{"节点 (2)", "节点 (3)"}) || stats[s.ID].Skipped != 1 || stats[s.ID].Success == 0 {
		t.Fatal("import")
	}
	status := api(m, nil).Body.String()
	for _, secret := range []string{"private", srv.URL, "pass", "example.org", "节点"} {
		if strings.Contains(status, secret) {
			t.Fatal("credential disclosure")
		}
	}
	before, _ := os.Stat(m.active() + "/panel.json")
	for _, url := range []string{"", srv.URL + "/reverse"} {
		add.Name = "new"
		add.Hours = 0
		add.URL = url
		if rev, err := m.update(add, ""); err != nil || rev != "" {
			t.Fatal("metadata or order changed config", err)
		}
	}
	if w := api(m, command{Action: "refresh", ID: s.ID}); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	after, _ := os.Stat(m.active() + "/panel.json")
	if !os.SameFile(before, after) || before.ModTime() != after.ModTime() {
		t.Fatal("rewrote unchanged config")
	}
	add.URL = srv.URL + "/bad"
	if api(m, add).Code != 400 {
		t.Fatal("invalid replacement accepted")
	}
	db, stats, _ = m.state()
	if db.Sources[0].URL != srv.URL+"/reverse" || stats[s.ID].Error == "" {
		t.Fatal("bad URL persisted")
	}
	rev, err := m.update(command{Action: "save", Name: "B", URL: srv.URL}, "")
	if err != nil {
		t.Fatal(err)
	}
	apply(t, m, rev, true)
	add.URL = srv.URL + "/replace"
	rev, err = m.update(add, "")
	if err != nil {
		t.Fatal(err)
	}
	apply(t, m, rev, false)
	db, stats, _ = m.state()
	if len(db.Sources[0].Tags) != 2 || stats[s.ID].Error == "" {
		t.Fatal("rollback")
	}
	rev, err = m.update(add, "")
	if err != nil {
		t.Fatal(err)
	}
	apply(t, m, rev, true)
	db, _, _ = m.state()
	if !slices.Equal(db.Sources[0].Tags, []string{"节点 (3)"}) || len(db.Sources[1].Tags) != 2 {
		t.Fatal("foreign nodes changed")
	}
	for _, src := range db.Sources {
		rev, err = m.update(command{Action: "delete", ID: src.ID}, "")
		if err != nil {
			t.Fatal(err)
		}
		apply(t, m, rev, true)
	}
	var panel object
	readJSON(m.active()+"/panel.json", &panel)
	nodes, err := configuredNodes(panel, catalog{})
	if err != nil || len(nodes) != 1 || nodes[0]["tag"] != "节点" {
		t.Fatal("manual node lost")
	}
}

func TestScheduleAndGuards(t *testing.T) {
	now := time.Now()
	s := subscription{Hours: 24}
	r := result{Attempt: now.Add(-2 * time.Hour).Unix()}
	if due(s, r, now, now) || !due(s, r, now, now.Add(24*time.Hour)) || due(s, result{}, now.Add(time.Minute), now) {
		t.Fatal("schedule")
	}
	r.Error = "failed"
	if !due(s, r, now, now) || due(s, r, now, now.Add(-90*time.Minute)) {
		t.Fatal("backoff")
	}
	s.Hours = 0
	if due(s, r, now, now) {
		t.Fatal("disabled")
	}
	for _, a := range []string{"127.0.0.1", "0.1.2.3", "10.2.3.4", "192.168.0.1", "100.64.1.1", "169.254.169.254", "198.18.0.1", "::ffff:127.0.0.1", "::1", "224.0.0.1", "240.0.0.1"} {
		if publicIP(netip.MustParseAddr(a)) {
			t.Fatal(a)
		}
	}
	if !publicIP(netip.MustParseAddr("1.1.1.1")) {
		t.Fatal("public IP")
	}
	m := fixture(t)
	m.trial = true
	if api(m, command{}).Code != 409 {
		t.Fatal("trial conflict")
	}
	m.trial = false
	for _, origin := range []string{"", "http://other"} {
		req := httptest.NewRequest("POST", "http://"+m.host+"/", nil)
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		m.ServeHTTP(w, req)
		if w.Code != 403 {
			t.Fatal("bad origin")
		}
	}
	if api(m, command{Name: strings.Repeat("a", 17000)}).Code != 400 {
		t.Fatal("body limit")
	}
}

func TestKeepLastAndProtectSelection(t *testing.T) {
	m := fixture(t)
	s := subscription{ID: "one", Name: "A", Tags: []string{"节点"}, Hours: 1}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, base64.StdEncoding.EncodeToString([]byte(strings.Replace(hy2, "test%40pass", "changed", 1))))
	}))
	defer srv.Close()
	s.URL = srv.URL
	m.transport = srv.Client().Transport
	db := catalog{Sources: []subscription{s}, Revision: "initial"}
	if err := atomicWrite(m.active()+"/subscriptions.json", encode(db)); err != nil {
		t.Fatal(err)
	}
	if api(m, command{Action: "delete", ID: s.ID}).Code != 400 || m.busy() {
		t.Fatal("removed last node")
	}
	refresh := command{Action: "refresh", ID: s.ID}
	m.validate = func([]byte) error { return errors.New("private detail") }
	if w := api(m, refresh); w.Code != 400 || strings.Contains(w.Body.String(), "private") || m.busy() {
		t.Fatal("invalid config staged")
	}
	_, stats, err := m.state()
	if err != nil || stats[s.ID].Error == "" || due(s, stats[s.ID], time.Time{}, time.Now()) {
		t.Fatal("missing backoff")
	}
	m.validate = func([]byte) error { return nil }
	rev, err := m.update(refresh, "")
	if err != nil {
		t.Fatal(err)
	}
	apply(t, m, rev, true)
	db, _, err = m.state()
	if err != nil || db.Sources[0].Tags[0] == "节点" {
		t.Fatal("reused cached selection for different node")
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestControl(t *testing.T) {
	m := fixture(t)
	call := func(method, origin, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://"+m.host+"/crproxy/control", strings.NewReader(body))
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		m.ServeHTTP(w, req)
		return w
	}
	origin := "http://" + m.host
	post := func(body string) int { return call("POST", origin, body).Code }
	const enable = `{"enabled":true}`
	const disable = `{"enabled":false}`
	if call("GET", "", "").Code != 503 || call("POST", "", enable).Code != 403 || call("POST", "http://other", enable).Code != 403 {
		t.Fatal("missing status or invalid origin accepted")
	}
	for _, body := range []string{`{}`, `{"enabled":null}`, `{"enabled":"false"}`, `{"enabled":true,"cmd":"stop"}`, enable + disable} {
		if post(body) != 400 || m.busy() {
			t.Fatal(body)
		}
	}
	status := m.run + "/status"
	if err := atomicWrite(status, []byte("panel off\n")); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Minute)
	if os.Chtimes(status, past, past) != nil || post(enable) != 503 || m.busy() {
		t.Fatal("stale supervisor")
	}
	if os.Chtimes(status, time.Now(), time.Now()) != nil || post(disable) != 200 || m.busy() {
		t.Fatal("idempotent disable")
	}
	m.trial = true
	if post(enable) != 409 {
		t.Fatal("trial conflict")
	}
	m.trial = false
	if post(enable) != 202 || post(enable) != 409 || api(m, command{}).Code != 409 {
		t.Fatal("switch not serialized")
	}
	data, _ := os.ReadFile(m.run + "/switch")
	if string(data) != "full" || exists(m.home+"/full") || !m.busy() {
		t.Fatal("only supervisor may commit mode")
	}
	m.slot = ""
	os.Remove(m.run + "/switch")
	os.Remove(m.run + "/lock")
	atomicWrite(m.home+"/full", nil)
	atomicWrite(status, []byte("bypass bypass\n"))
	w := call("GET", "", "")
	var state object
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &state) != nil || state["enabled"] != true || state["mode"] != "bypass" || state["udp"] != "bypass" || api(m, nil).Code != 404 || post(disable) != 202 {
		t.Fatal("root layout or fallback status", w.Body.String())
	}
}

func TestConcurrentTimeout(t *testing.T) {
	m := fixture(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error)
	m.transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		close(entered)
		<-release
		return nil, context.DeadlineExceeded
	})
	c := command{Action: "save", Name: "A", URL: "https://example.org/?token=hidden"}
	go func() { _, err := m.update(c, ""); done <- err }()
	<-entered
	_, err := m.update(c, "")
	close(release)
	first := <-done
	if !errors.Is(err, errBusy) || first == nil || strings.Contains(first.Error(), "hidden") || m.busy() {
		t.Fatal("timeout lock or disclosure")
	}
}
