package mdns

import (
	"net"
	"testing"

	"golang.org/x/net/dns/dnsmessage"
)

func testResponder(t *testing.T) *responder {
	t.Helper()
	return &responder{
		cfg:      Config{Service: "_ion._tcp", Instance: "ion-box", Host: "box", Port: 1883, TXT: []string{"v=1"}},
		svc:      dnsmessage.MustNewName("_ion._tcp.local."),
		inst:     dnsmessage.MustNewName("ion-box._ion._tcp.local."),
		host:     dnsmessage.MustNewName("box.local."),
		services: dnsmessage.MustNewName("_services._dns-sd._udp.local."),
	}
}

// A PTR query from a 5353 querier gets PTR in answers, SRV/TXT/A in
// additionals, with the cache-flush bit on the unique records and no question.
func TestBuildMulticastPTR(t *testing.T) {
	r := testResponder(t)
	msg, err := r.build(7, false, nil, wanted{ptr: true}, net.IPv4(192, 168, 1, 10), ttlUnique)
	if err != nil {
		t.Fatal(err)
	}
	var m dnsmessage.Message
	if err := m.Unpack(msg); err != nil {
		t.Fatal(err)
	}
	if m.ID != 0 || !m.Response || len(m.Questions) != 0 {
		t.Fatalf("header: %+v, %d questions", m.Header, len(m.Questions))
	}
	if len(m.Answers) != 1 || m.Answers[0].Header.Type != dnsmessage.TypePTR {
		t.Fatalf("answers: %v", m.Answers)
	}
	if len(m.Additionals) != 3 {
		t.Fatalf("additionals: %v", m.Additionals)
	}
	for _, rr := range m.Additionals {
		if rr.Header.Class&cacheFlush == 0 {
			t.Errorf("%v without cache-flush", rr.Header.Type)
		}
		switch b := rr.Body.(type) {
		case *dnsmessage.SRVResource:
			if b.Port != 1883 || b.Target.String() != "box.local." {
				t.Errorf("srv: %+v", b)
			}
		case *dnsmessage.AResource:
			if b.A != [4]byte{192, 168, 1, 10} {
				t.Errorf("a: %v", b.A)
			}
		}
	}
}

// Goodbye: every TTL is 0.
func TestBuildGoodbye(t *testing.T) {
	r := testResponder(t)
	msg, err := r.build(0, false, nil, wanted{ptr: true, srv: true, txt: true, a: true}, net.IPv4(10, 0, 0, 1), 0)
	if err != nil {
		t.Fatal(err)
	}
	var m dnsmessage.Message
	if err := m.Unpack(msg); err != nil {
		t.Fatal(err)
	}
	for _, rr := range append(m.Answers, m.Additionals...) {
		if rr.Header.TTL != 0 {
			t.Errorf("%v ttl %d", rr.Header.Type, rr.Header.TTL)
		}
	}
	if len(m.Answers) != 4 {
		t.Errorf("answers: %d", len(m.Answers))
	}
}
