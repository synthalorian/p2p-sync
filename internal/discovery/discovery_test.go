package discovery

import (
	"net"
	"reflect"
	"testing"

	"github.com/grandcat/zeroconf"
)

type foundPeer struct {
	name string
	host string
	port int
}

func TestHandleEntriesDistinguishesSelfFromSameNamedPeers(t *testing.T) {
	d := New("shared-node", 9001)

	var got []foundPeer
	d.OnPeerFound = func(name, host string, port int) {
		got = append(got, foundPeer{name: name, host: host, port: port})
	}

	entries := make(chan *zeroconf.ServiceEntry, 8)
	entries <- nil
	entries <- &zeroconf.ServiceEntry{
		ServiceRecord: zeroconf.ServiceRecord{Instance: "shared-node"},
		Port:          9001,
		AddrIPv4:      []net.IP{net.ParseIP("192.0.2.10")},
	}
	entries <- &zeroconf.ServiceEntry{
		ServiceRecord: zeroconf.ServiceRecord{Instance: "shared-node"},
		Port:          9001,
		AddrIPv4:      []net.IP{net.ParseIP("127.0.0.1")},
	}
	entries <- &zeroconf.ServiceEntry{
		ServiceRecord: zeroconf.ServiceRecord{Instance: "shared-node"},
		Port:          9002,
		AddrIPv4:      []net.IP{net.ParseIP("127.0.0.1")},
	}
	entries <- &zeroconf.ServiceEntry{
		ServiceRecord: zeroconf.ServiceRecord{Instance: "remote-v6"},
		Port:          9003,
		AddrIPv6:      []net.IP{net.ParseIP("2001:db8::1")},
	}
	entries <- &zeroconf.ServiceEntry{
		ServiceRecord: zeroconf.ServiceRecord{Instance: "by-hostname"},
		HostName:      "peerhost.local.",
		Port:          9004,
	}
	entries <- &zeroconf.ServiceEntry{
		ServiceRecord: zeroconf.ServiceRecord{Instance: "no-address"},
		Port:          9005,
	}
	close(entries)

	d.handleEntries(entries)

	want := []foundPeer{
		{name: "shared-node", host: "192.0.2.10", port: 9001},
		{name: "shared-node", host: "127.0.0.1", port: 9002},
		{name: "remote-v6", host: "2001:db8::1", port: 9003},
		{name: "by-hostname", host: "peerhost.local.", port: 9004},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("OnPeerFound calls = %+v, want %+v", got, want)
	}
}
