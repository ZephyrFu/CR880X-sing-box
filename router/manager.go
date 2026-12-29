package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

type manager struct {
	home, run, slot, host string
	trial                 bool
	transport             http.RoundTripper
	validate              func([]byte) error
	selected              func() string
	started               time.Time
}

type command struct {
	Action, ID, Name, URL string
	Hours                 int
}

type result struct {
	Attempt int64  `json:"attempt"`
	Success int64  `json:"success"`
	Skipped int    `json:"skipped"`
	Error   string `json:"error"`
	Pending string `json:"pending,omitempty"`
}

type summary struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Hours int    `json:"hours"`
	Count int    `json:"count"`
	result
}

var errStorage = errors.New("配置读写失败，请检查存储空间和文件")
var errBusy = errors.New("正在试跑或应用配置，请稍后再试")

func readJSON(path string, dst any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, dst)
}

func atomicWrite(name string, b []byte) error {
	dir := filepath.Dir(name)
	f, err := os.CreateTemp(dir, ".write-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), name); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func encode(v any) []byte {
	// Only JSON-derived values and concrete state structs reach this boundary.
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func exists(path string) bool     { _, err := os.Stat(path); return err == nil }
func (m *manager) active() string { return filepath.Join(m.home, m.slot) }
func (m *manager) busy() bool     { return exists(m.run+"/lock") || exists(m.run+"/stop") }

func (m *manager) state() (catalog, map[string]result, error) {
	var db catalog
	stats := map[string]result{}
	if readJSON(m.active()+"/subscriptions.json", &db) != nil || db.Revision == "" {
		return db, nil, errStorage
	}
	if err := readJSON(m.run+"/results", &stats); err != nil && !os.IsNotExist(err) {
		return db, nil, errStorage
	}
	for id, r := range stats {
		if r.Pending == "" {
			continue
		}
		if r.Pending == db.Revision {
			r.Success = r.Attempt
		} else {
			r.Error = "应用失败，已恢复原配置"
		}
		r.Pending = ""
		stats[id] = r
	}
	return db, stats, nil
}

func due(s subscription, r result, first, now time.Time) bool {
	if s.Hours == 0 {
		return false
	}
	if r.Attempt == 0 {
		return !now.Before(first)
	}
	interval := time.Duration(s.Hours) * time.Hour
	if r.Error != "" {
		interval = min(interval, time.Hour)
	}
	return !now.Before(time.Unix(r.Attempt, 0).Add(interval))
}

func (m *manager) schedule(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			if m.busy() {
				continue
			}
			db, stats, err := m.state()
			if err != nil {
				continue
			}
			for i, s := range db.Sources {
				if due(s, stats[s.ID], m.started.Add(time.Duration(i+1)*time.Minute), now) {
					m.update(command{Action: "refresh", ID: s.ID}, db.Revision)
					break
				}
			}
		}
	}
}

func (m *manager) lock() bool {
	return !m.trial && !m.busy() && os.Mkdir(m.run+"/lock", 0700) == nil
}

func (m *manager) control(w http.ResponseWriter, r *http.Request, fail func(int, string)) {
	var target struct{ Enabled *bool }
	var handedOff bool
	if r.Method == http.MethodPost {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128))
		dec.DisallowUnknownFields()
		if dec.Decode(&target) != nil || target.Enabled == nil || dec.Decode(new(any)) != io.EOF {
			fail(400, "请选择开启或关闭代理")
			return
		}
		if !m.lock() {
			fail(409, errBusy.Error())
			return
		}
		defer func() {
			if !handedOff {
				os.Remove(m.run + "/lock")
			}
		}()
	}
	path := m.run + "/status"
	info, err := os.Stat(path)
	data, readErr := os.ReadFile(path)
	mode, udp, ok := strings.Cut(strings.TrimSpace(string(data)), " ")
	if err != nil || readErr != nil || time.Since(info.ModTime()).Abs() >= 15*time.Second || !ok {
		fail(503, "暂时无法确认代理状态")
		return
	}
	enabled := exists(m.home + "/full")
	pending := exists(m.run + "/switch")
	if target.Enabled != nil {
		if mode == "trial" || pending || exists(m.run+"/stop") || exists(m.run+"/apply") || exists(m.run+"/request") {
			fail(409, errBusy.Error())
			return
		}
		if *target.Enabled != enabled {
			next := "panel"
			if *target.Enabled {
				next = "full"
			}
			if atomicWrite(m.run+"/switch", []byte(next)) != nil {
				fail(500, errStorage.Error())
				return
			}
			handedOff = true
			pending = true
			w.WriteHeader(202)
		}
	}
	w.Write(encode(object{"mode": mode, "enabled": enabled, "udp": udp, "busy": m.busy(), "pending": pending, "failed": exists(m.run + "/switch.failed")}))
}

func (m *manager) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	fail := func(code int, msg string) { w.WriteHeader(code); w.Write(encode(object{"error": msg})) }
	origin := r.Header.Get("Origin")
	if r.Host != m.host || r.URL.RawQuery != "" || r.Header.Get("Upgrade") != "" || (origin != "" && origin != "http://"+m.host) {
		fail(403, "来源无效")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		fail(405, "不支持的操作")
		return
	}
	if r.Method == http.MethodPost {
		typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if origin != "http://"+m.host || typ != "application/json" {
			fail(403, "请使用同源管理页面")
			return
		}
	}
	if r.URL.Path == "/crproxy/control" {
		m.control(w, r, fail)
		return
	}
	rules := r.URL.Path == "/crproxy/rules"
	if m.slot == "" || (!rules && r.URL.Path != "/crproxy/subscriptions") {
		fail(404, "当前安装不支持此功能")
		return
	}
	if r.Method == http.MethodGet {
		db, stats, err := m.state()
		if err != nil {
			fail(500, err.Error())
			return
		}
		failed, _ := os.ReadFile(m.run + "/failed")
		state := object{"revision": db.Revision, "failed": strings.TrimSpace(string(failed)), "trial": m.trial, "busy": m.busy()}
		if rules {
			state["items"] = append([]customRule{}, db.Rules...)
		} else {
			items := make([]summary, 0, len(db.Sources))
			for _, s := range db.Sources {
				items = append(items, summary{s.ID, s.Name, s.Hours, len(s.Tags), stats[s.ID]})
			}
			state["items"] = items
		}
		w.Write(encode(state))
		return
	}
	var c command
	var change struct {
		Revision string
		Items    []customRule
	}
	var payload any = &c
	limit := int64(16 << 10)
	if rules {
		payload, limit = &change, 96<<10
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if errors.As(err, new(*http.MaxBytesError)) && rules {
		fail(413, "规则请求超过 96 KiB")
		return
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err != nil || dec.Decode(payload) != nil || dec.Decode(new(any)) != io.EOF {
		fail(400, "请求格式或大小无效")
		return
	}
	var revision string
	if rules {
		revision, err = m.saveRules(change.Revision, change.Items)
	} else {
		revision, err = m.update(c, "")
	}
	if err != nil {
		code := 400
		if err == errBusy || err == errConflict {
			code = 409
		} else if err == errStorage {
			code = 500
		}
		fail(code, err.Error())
		return
	}
	if revision != "" {
		w.WriteHeader(202)
	}
	w.Write(encode(object{"pending": revision != "", "revision": revision}))
}

func (m *manager) update(c command, expected string) (revision string, err error) {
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
	if expected != "" && expected != db.Revision {
		return "", errBusy
	}
	before := encode(db)
	idx := slices.IndexFunc(db.Sources, func(s subscription) bool { return s.ID == c.ID })
	added := c.Action == "save" && c.ID == ""
	if added {
		idx = len(db.Sources)
		db.Sources = append(db.Sources, subscription{ID: randomHex(12)})
	} else if idx < 0 {
		return "", errors.New("找不到订阅")
	}
	s := &db.Sources[idx]
	if expected != "" && !due(*s, stats[s.ID], m.started.Add(time.Duration(idx+1)*time.Minute), time.Now()) {
		return "", nil
	}
	switch c.Action {
	case "save":
		s.Name = strings.TrimSpace(c.Name)
		s.Hours = c.Hours
		if !clean(s.Name) || len(s.Name) == 0 || len(s.Name) > 128 || strings.Contains(s.Name, "://") || !slices.Contains([]int{0, 1, 6, 12, 24, 48, 168}, s.Hours) {
			return "", errors.New("请检查名称和更新周期")
		}
		if !added && (c.URL == "" || c.URL == s.URL) {
			if data := encode(db); !bytes.Equal(data, before) && atomicWrite(m.active()+"/subscriptions.json", data) != nil {
				return "", errStorage
			}
			return "", nil
		}
		if !strings.HasPrefix(c.URL, "https://") {
			return "", errors.New("需要 HTTPS 订阅地址")
		}
		s.URL = c.URL
	case "refresh", "delete":
	default:
		return "", errors.New("操作无效")
	}
	panel, trial, nodes, err := m.configs(db)
	if err != nil {
		return "", err
	}
	var batch []object
	r := result{Attempt: time.Now().Unix(), Success: stats[s.ID].Success}
	for id := range stats {
		if !slices.ContainsFunc(db.Sources, func(src subscription) bool { return src.ID == id }) {
			delete(stats, id)
		}
	}
	id := s.ID
	if c.Action != "delete" {
		defer func() {
			if err != nil && !added {
				r.Pending = ""
				r.Error = err.Error()
				stats[id] = r
				if atomicWrite(m.run+"/results", encode(stats)) != nil {
					err = errStorage
				}
			}
		}()
		batch, r.Skipped, err = parseSource(s.URL, len(nodes)-len(s.Tags), m.transport)
		if err != nil {
			return "", err
		}
	}
	merged := mergeNodes(nodes, batch, s, db.Reserved, m.selected())
	if len(merged) == 0 {
		return "", errors.New("请先添加其他节点，不能删除最后一个节点")
	}
	if c.Action == "delete" {
		db.Sources = slices.Delete(db.Sources, idx, idx+1)
	}
	changed := !bytes.Equal(encode(nodes), encode(merged))
	if changed {
		db.Revision = randomHex(12)
		out := append([]object{{"type": "direct", "tag": "direct"}, selector(merged)}, merged...)
		panel["outbounds"] = out
		trial["outbounds"] = out
		if err = m.stage(db, panel, trial); err != nil {
			return "", err
		}
		r.Pending = db.Revision
	} else {
		if data := encode(db); !bytes.Equal(before, data) && atomicWrite(m.active()+"/subscriptions.json", data) != nil {
			return "", errStorage
		}
		r.Success = r.Attempt
	}
	stats[id] = r
	if atomicWrite(m.run+"/results", encode(stats)) != nil {
		return "", errStorage
	}
	if !changed {
		return "", nil
	}
	return m.requestApply(db.Revision)
}

func (m *manager) requestApply(revision string) (string, error) {
	if exists(m.run+"/stop") || atomicWrite(m.run+"/apply", []byte(revision)) != nil {
		return "", errStorage
	}
	return revision, nil
}

func (m *manager) configs(db catalog) (object, object, []object, error) {
	var panel, trial object
	if readJSON(m.active()+"/panel.json", &panel) != nil || readJSON(m.active()+"/trial.json", &trial) != nil || !bytes.Equal(encode(panel["outbounds"]), encode(trial["outbounds"])) {
		return nil, nil, nil, errStorage
	}
	nodes, err := configuredNodes(panel, db)
	return panel, trial, nodes, err
}

func configuredNodes(panel object, db catalog) ([]object, error) {
	out, _ := panel["outbounds"].([]any)
	if len(out) < 3 || len(out) > maxNodes+2 {
		return nil, errStorage
	}
	direct, _ := out[0].(object)
	group, _ := out[1].(object)
	if direct["type"] != "direct" || direct["tag"] != "direct" || group["tag"] != "PROXY" || group["type"] != "selector" {
		return nil, errStorage
	}
	nodes := make([]object, 0, len(out)-2)
	tags := map[string]bool{}
	for _, entry := range out[2:] {
		n, _ := entry.(object)
		tag, _ := n["tag"].(string)
		if tag == "" || tags[tag] {
			return nil, errStorage
		}
		tags[tag] = true
		nodes = append(nodes, n)
	}
	for _, s := range db.Sources {
		for _, tag := range s.Tags {
			if !tags[tag] {
				return nil, errStorage
			}
			delete(tags, tag)
		}
	}
	return nodes, nil
}

func identity(n object) [32]byte {
	copy := maps.Clone(n)
	delete(copy, "tag")
	return sha256.Sum256(encode(copy))
}

func mergeNodes(nodes, batch []object, s *subscription, reserved []string, selected string) []object {
	used := map[string]bool{selected: true}
	for _, tag := range reserved {
		used[tag] = true
	}
	incoming := map[[32]byte][]int{}
	for i, n := range batch {
		key := identity(n)
		incoming[key] = append(incoming[key], i)
	}
	var merged []object
	var tags []string
	for _, n := range nodes {
		tag := n["tag"].(string)
		used[tag] = true
		if slices.Contains(s.Tags, tag) {
			key := identity(n)
			indices := incoming[key]
			if len(indices) == 0 {
				continue
			}
			batch[indices[0]] = nil
			incoming[key] = indices[1:]
			tags = append(tags, tag)
		}
		merged = append(merged, n)
	}
	for _, n := range batch {
		if n != nil {
			tags = append(tags, assignTag(n, used))
			merged = append(merged, n)
		}
	}
	s.Tags = tags
	return merged
}

func (m *manager) stage(db catalog, panel, trial object) error {
	next := "b"
	if m.slot == "b" {
		next = "a"
	}
	dir := m.home + "/" + next
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return errStorage
	}
	files := map[string][]byte{"panel.json": encode(panel), "trial.json": encode(trial), "subscriptions.json": encode(db)}
	var fs syscall.Statfs_t
	if syscall.Statfs(m.home, &fs) != nil {
		return errStorage
	}
	needed := uint64(1 << 20)
	for name, data := range files {
		needed += uint64(len(data))
		if name != "subscriptions.json" && m.validate(data) != nil {
			return errors.New("配置校验失败，未应用")
		}
	}
	if uint64(fs.Bavail)*uint64(fs.Bsize) < needed {
		return errStorage
	}
	for name, data := range files {
		if atomicWrite(dir+"/"+name, data) != nil {
			return errStorage
		}
	}
	if atomicWrite(m.home+"/next", []byte(next+"\n")) != nil {
		return errStorage
	}
	return nil
}
