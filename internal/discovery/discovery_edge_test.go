package discovery

import (
	"context"
	"errors"
	"net"
	"reflect"
	"testing"

	"github.com/grandcat/zeroconf"
)

func TestNewDefaultsAndStopCancelsContext(t *testing.T) {
	d := New("node-alpha", 4242)
	if d.Name != "node-alpha" || d.Port != 4242 {
		t.Fatalf("New fields Name=%q Port=%d, want node-alpha/4242", d.Name, d.Port)
	}
	if d.ServiceType != "_p2psync._tcp" || d.Domain != "local" {
		t.Fatalf("ServiceType=%q Domain=%q, want _p2psync._tcp/local", d.ServiceType, d.Domain)
	}
	if d.ctx == nil || d.cancel == nil || d.ctx.Err() != nil {
		t.Fatalf("expected active context on New, got ctx=%v err=%v", d.ctx, d.ctx.Err())
	}
	if d.OnPeerFound != nil || d.server != nil || d.resolver != nil {
		t.Fatalf("expected zero-value callbacks and network handles before Start")
	}

	d.Stop()
	if !errors.Is(d.ctx.Err(), context.Canceled) {
		t.Fatalf("ctx.Err() after Stop = %v, want context.Canceled", d.ctx.Err())
	}
	d.Stop()
}

func TestIsSelfEndpointRules(t *testing.T) {
	d := New("self-node", 9000)
	localIPs := map[string]bool{
		"192.168.10.5": true,
		"2001:db8::5":  true,
	}

	cases := []struct {
		name     string
		entry    *zeroconf.ServiceEntry
		nilIPMap bool
		want     bool
	}{
		{
			name:  "different port loopback v4 is not self",
			entry: &zeroconf.ServiceEntry{Port: 9001, AddrIPv4: []net.IP{net.ParseIP("127.0.0.1")}},
			want:  false,
		},
		{
			name:  "different port local interface v4 is not self",
			entry: &zeroconf.ServiceEntry{Port: 9001, AddrIPv4: []net.IP{net.ParseIP("192.168.10.5")}},
			want:  false,
		},
		{
			name:  "same port remote v4 is peer",
			entry: &zeroconf.ServiceEntry{Port: 9000, AddrIPv4: []net.IP{net.ParseIP("203.0.113.7")}},
			want:  false,
		},
		{
			name:  "same port local non-loopback v4 four byte slice",
			entry: &zeroconf.ServiceEntry{Port: 9000, AddrIPv4: []net.IP{{192, 168, 10, 5}}},
			want:  true,
		},
		{
			name:  "same port ipv6 loopback",
			entry: &zeroconf.ServiceEntry{Port: 9000, AddrIPv6: []net.IP{net.ParseIP("::1")}},
			want:  true,
		},
		{
			name:  "same port ipv6 expanded loopback",
			entry: &zeroconf.ServiceEntry{Port: 9000, AddrIPv6: []net.IP{net.ParseIP("0:0:0:0:0:0:0:1")}},
			want:  true,
		},
		{
			name:  "same port local ipv6 matches canonical map key",
			entry: &zeroconf.ServiceEntry{Port: 9000, AddrIPv6: []net.IP{net.ParseIP("2001:0db8:0000:0000:0000:0000:0000:0005")}},
			want:  true,
		},
		{
			name:  "nil ip entries skipped without match",
			entry: &zeroconf.ServiceEntry{Port: 9000, AddrIPv4: []net.IP{nil}, AddrIPv6: []net.IP{nil}},
			want:  false,
		},
		{
			name:  "nil v4 skipped and later local v4 matched",
			entry: &zeroconf.ServiceEntry{Port: 9000, AddrIPv4: []net.IP{nil, net.ParseIP("192.168.10.5")}},
			want:  true,
		},
		{
			name:  "remote v4 list falls through to matching v6 list",
			entry: &zeroconf.ServiceEntry{Port: 9000, AddrIPv4: []net.IP{net.ParseIP("203.0.113.7")}, AddrIPv6: []net.IP{net.ParseIP("2001:db8::5")}},
			want:  true,
		},
		{
			name:  "local v4 and remote v6 still self",
			entry: &zeroconf.ServiceEntry{Port: 9000, AddrIPv4: []net.IP{net.ParseIP("192.168.10.5")}, AddrIPv6: []net.IP{net.ParseIP("2001:db8::99")}},
			want:  true,
		},
		{
			name:     "nil localIP map does not match remote v4",
			entry:    &zeroconf.ServiceEntry{Port: 9000, AddrIPv4: []net.IP{net.ParseIP("192.168.10.5")}},
			nilIPMap: true,
			want:     false,
		},
		{
			name:     "nil localIP map still matches loopback",
			entry:    &zeroconf.ServiceEntry{Port: 9000, AddrIPv4: []net.IP{net.ParseIP("127.0.0.1")}},
			nilIPMap: true,
			want:     true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ips := localIPs
			if tc.nilIPMap {
				ips = nil
			}
			if got := d.isSelf(tc.entry, ips); got != tc.want {
				t.Fatalf("isSelf(%+v) = %v, want %v", tc.entry, got, tc.want)
			}
		})
	}
}

func TestHandleEntriesNilCallbackDoesNotPanic(t *testing.T) {
	d := New("node", 7000)
	entries := make(chan *zeroconf.ServiceEntry, 1)
	entries <- &zeroconf.ServiceEntry{
		ServiceRecord: zeroconf.ServiceRecord{Instance: "remote"},
		Port:          7001,
		AddrIPv4:      []net.IP{net.ParseIP("192.0.2.20")},
	}
	close(entries)

	d.handleEntries(entries)
}

func TestHandleEntriesAddressPrecedenceAndIPv6Self(t *testing.T) {
	d := New("node", 7000)
	var got []foundPeer
	d.OnPeerFound = func(name, host string, port int) {
		got = append(got, foundPeer{name: name, host: host, port: port})
	}

	entries := make(chan *zeroconf.ServiceEntry, 3)
	entries <- &zeroconf.ServiceEntry{
		ServiceRecord: zeroconf.ServiceRecord{Instance: "all-addrs"},
		Port:          7101,
		AddrIPv4:      []net.IP{net.ParseIP("192.0.2.1"), net.ParseIP("192.0.2.2")},
		AddrIPv6:      []net.IP{net.ParseIP("2001:db8::1")},
		HostName:      "all.local.",
	}
	entries <- &zeroconf.ServiceEntry{
		ServiceRecord: zeroconf.ServiceRecord{Instance: "v6-and-host"},
		Port:          7102,
		AddrIPv6:      []net.IP{net.ParseIP("2001:db8::2"), net.ParseIP("2001:db8::3")},
		HostName:      "v6.local.",
	}
	entries <- &zeroconf.ServiceEntry{
		ServiceRecord: zeroconf.ServiceRecord{Instance: "self-v6-loopback"},
		Port:          7000,
		AddrIPv6:      []net.IP{net.ParseIP("::1")},
	}
	close(entries)

	d.handleEntries(entries)

	want := []foundPeer{
		{name: "all-addrs", host: "192.0.2.1", port: 7101},
		{name: "v6-and-host", host: "2001:db8::2", port: 7102},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("OnPeerFound calls = %+v, want %+v", got, want)
	}
}
