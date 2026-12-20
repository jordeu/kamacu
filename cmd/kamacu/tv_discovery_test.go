package main

import (
	"context"
	"flag"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/zeroconf/v2"
)

func TestTVDiscoveryFlags(t *testing.T) {
	const allowed = "--allowed-host=tv.example.test"
	const enable = "--tv-discovery"
	longHost := strings.Repeat(strings.Repeat("x", 62)+".", 3) + strings.Repeat("y", 63)
	for _, tt := range []struct {
		args []string
		want string
		port int
	}{
		{nil, "", 0},
		{[]string{allowed}, "", 0},
		{[]string{allowed, enable + "=false"}, "", 0},
		{[]string{enable, allowed}, "tv.example.test", 443},
		{[]string{enable, "--allowed-host=192.168.10.2"}, "192.168.10.2", 443},
		{[]string{enable, "--allowed-host=127.tv.example"}, "127.tv.example", 443},
		{[]string{allowed, "--allowed-host=other.test", enable + "=https://TV.EXAMPLE.test:8443/"}, "tv.example.test", 8443},
		{[]string{enable}, "invalid", 0},
		{[]string{allowed, enable + "="}, "invalid", 0},
		{[]string{enable, "--allowed-host=localhost"}, "invalid", 0},
		{[]string{enable, "--allowed-host=127.0.0.2"}, "invalid", 0},
		{[]string{enable, "--allowed-host=127.1"}, "invalid", 0},
		{[]string{enable, "--allowed-host=2130706433"}, "invalid", 0},
		{[]string{enable, "--allowed-host=0x7f000001"}, "invalid", 0},
		{[]string{enable, "--allowed-host=0177.0.0.1"}, "invalid", 0},
		{[]string{enable, "--allowed-host=224.0.0.251"}, "invalid", 0},
		{[]string{enable, "--allowed-host=192.168.10.256"}, "invalid", 0},
		{[]string{enable, "--allowed-host=" + longHost}, "invalid", 0},
		{[]string{allowed, "--allowed-host=other.test", enable}, "invalid", 0},
		{[]string{allowed, enable + "=https://other.test"}, "invalid", 0},
		{[]string{allowed, enable + "=https://[tv.example.test]"}, "invalid", 0},
		{[]string{allowed, enable + "=http://tv.example.test"}, "invalid", 0},
		{[]string{allowed, enable + "=https://user@tv.example.test"}, "invalid", 0},
		{[]string{allowed, enable + "=https://tv.example.test/api"}, "invalid", 0},
		{[]string{allowed, enable + "=https://tv.example.test?q=1"}, "invalid", 0},
		{[]string{allowed, enable + "=https://tv.example.test#token"}, "invalid", 0},
		{[]string{allowed, enable + "=https://tv.example.test:0"}, "invalid", 0},
		{[]string{allowed, enable + "=https://tv.example.test:65536"}, "invalid", 0},
	} {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			var cmd serveCmd
			flags := flag.NewFlagSet("serve", flag.ContinueOnError)
			flags.SetOutput(io.Discard)
			cmd.SetFlags(flags)
			err := flags.Parse(tt.args)
			var target *tvAddress
			if err == nil {
				target, err = cmd.discoveryTarget()
			}
			if cmd.addr != "127.0.0.1:7333" || cmd.insecureAllowRemote {
				t.Fatal("discovery widened the HTTP listener")
			}
			switch tt.want {
			case "invalid":
				if err == nil {
					t.Fatal("invalid configuration accepted")
				}
			case "":
				if err != nil || target != nil {
					t.Fatalf("discovery should be off, got %+v, %v", target, err)
				}
			default:
				if err != nil || target == nil || *target != (tvAddress{tt.want, tt.port}) {
					t.Fatalf("got %+v, %v", target, err)
				}
			}
		})
	}
}

// Multicast is opt-in in tests as well as on real servers. Only a reserved
// test hostname is published, with no listener on the advertised port.
func TestTVDiscoveryLAN(t *testing.T) {
	if os.Getenv("KAMACU_DISCOVERY_TEST") != "1" {
		t.Skip("set KAMACU_DISCOVERY_TEST=1 on a multicast-capable LAN")
	}
	address := tvAddress{"kamacu-discovery.example.test", 8443}
	server, err := address.announce()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Shutdown()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	entries := make(chan *zeroconf.ServiceEntry, 16)
	done := make(chan error, 1)
	go func() { done <- zeroconf.Browse(ctx, tvService, "local.", entries) }()
	for {
		select {
		case item, ok := <-entries:
			if !ok {
				t.Fatal("discovery ended before receiving test announcement")
			}
			if !slices.Contains(item.Text, "host="+address.host) {
				continue
			}
			if item.Port != address.port || !slices.Contains(item.Text, "txtvers=1") || len(item.Text) != 2 {
				t.Fatal("unexpected Kamacu service port or TXT records")
			}
			cancel()
			<-done
			return
		case err := <-done:
			t.Fatalf("browser stopped before receiving test announcement: %v", err)
		case <-ctx.Done():
			t.Fatal("no Kamacu service announcement received")
		}
	}
}
