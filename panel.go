//go:build with_clash_api

package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/experimental/clashapi"
	"github.com/sagernet/sing-box/option"
	sj "github.com/sagernet/sing/common/json"
	"github.com/sagernet/sing/service"
)

func init() { clashapi.RouterHandler = newManager }

func newManager(ctx context.Context, opts option.ClashAPIOptions) http.Handler {
	slot := os.Getenv("CRPROXY_SLOT")
	if (slot != "" && slot != "a" && slot != "b") || opts.Secret == "" {
		return http.NotFoundHandler()
	}
	m := &manager{home: "/etc/crproxy", run: "/tmp/crproxy", slot: slot, host: opts.ExternalController, trial: os.Getenv("CRPROXY_MODE") == "trial", started: time.Now()}
	if slot == "" {
		return m
	}
	m.validate = func(b []byte) error { _, err := sj.UnmarshalExtendedContext[option.Options](ctx, b); return err }
	m.selected = func() string {
		if cache := service.FromContext[adapter.CacheFile](ctx); cache != nil {
			return cache.LoadSelected("PROXY")
		}
		return ""
	}
	if !m.trial {
		go m.schedule(ctx)
		if exists(m.run + "/apply") {
			go m.verify(ctx, opts.Secret)
		}
	}
	return m
}

func (m *manager) verify(ctx context.Context, secret string) {
	expected, err := os.ReadFile(m.run + "/apply")
	if err != nil {
		return
	}
	db, _, err := m.state()
	if err != nil || db.Revision != string(expected) {
		return
	}
	client := http.Client{Timeout: time.Second, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for range 20 {
		select {
		case <-ctx.Done():
			return
		case <-time.After(150 * time.Millisecond):
		}
		req, err := http.NewRequestWithContext(ctx, "GET", "http://"+m.host+"/proxies/PROXY", nil)
		if err != nil {
			return
		}
		req.Header.Set("Authorization", "Bearer "+secret)
		res, err := client.Do(req)
		if err != nil {
			continue
		}
		var group struct {
			Now string
			All []string
		}
		err = json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(&group)
		res.Body.Close()
		if res.StatusCode == 200 && err == nil && slices.Contains(group.All, group.Now) {
			atomicWrite(m.run+"/verified", expected)
			return
		}
	}
}
