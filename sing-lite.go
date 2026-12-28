package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/sagernet/sing-box"
	"github.com/sagernet/sing-box/adapter/certificate"
	"github.com/sagernet/sing-box/adapter/endpoint"
	"github.com/sagernet/sing-box/adapter/inbound"
	"github.com/sagernet/sing-box/adapter/outbound"
	"github.com/sagernet/sing-box/adapter/service"
	"github.com/sagernet/sing-box/dns"
	"github.com/sagernet/sing-box/dns/transport"
	"github.com/sagernet/sing-box/dns/transport/fakeip"
	"github.com/sagernet/sing-box/dns/transport/local"
	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing-box/protocol/direct"
	"github.com/sagernet/sing-box/protocol/group"
	"github.com/sagernet/sing-box/protocol/hysteria2"
	"github.com/sagernet/sing-box/protocol/redirect"
	"github.com/sagernet/sing-box/protocol/socks"
	"github.com/sagernet/sing-box/protocol/tun"
	"github.com/sagernet/sing-box/protocol/vless"
	"github.com/sagernet/sing-box/protocol/vmess"
	"github.com/sagernet/sing/common/json"
)

func main() {
	config := flag.String("c", "config.json", "JSON configuration file")
	flag.Parse()
	data, err := os.ReadFile(*config)
	if err != nil {
		log.Fatal(err)
	}
	in := inbound.NewRegistry()
	tun.RegisterInbound(in)
	redirect.RegisterRedirect(in)
	direct.RegisterInbound(in)
	socks.RegisterInbound(in)
	vmess.RegisterInbound(in)
	vless.RegisterInbound(in)
	hysteria2.RegisterInbound(in)
	out := outbound.NewRegistry()
	direct.RegisterOutbound(out)
	group.RegisterSelector(out)
	group.RegisterURLTest(out)
	vmess.RegisterOutbound(out)
	vless.RegisterOutbound(out)
	hysteria2.RegisterOutbound(out)
	d := dns.NewTransportRegistry()
	transport.RegisterUDP(d)
	transport.RegisterTCP(d)
	transport.RegisterTLS(d)
	transport.RegisterHTTPS(d)
	local.RegisterTransport(d)
	fakeip.RegisterTransport(d)
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	ctx = box.Context(ctx, in, out, endpoint.NewRegistry(), d, service.NewRegistry(), certificate.NewRegistry())
	opts, err := json.UnmarshalExtendedContext[option.Options](ctx, data)
	if err != nil {
		log.Fatal(err)
	}
	instance, err := box.New(box.Options{Context: ctx, Options: opts})
	if err != nil {
		log.Fatal(err)
	}
	if err = instance.Start(); err != nil {
		log.Fatal(err)
	}
	<-ctx.Done()
	if err = instance.Close(); err != nil {
		log.Fatal(err)
	}
}
