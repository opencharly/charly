package publication

import (
	"context"
	"fmt"
	"net"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

var within = spec.PortRange{From: 40000, To: 40009}

func anyPort(Endpoint, int) bool { return true }

// published is an endpoint on the guest port and with the `port` a document writes: "", "auto" or a number.
func published(name, guest, port string) Endpoint {
	e := Endpoint{Name: name, Guest: guest, Transport: "tcp", Publication: spec.Publication{Address: "127.0.0.1"}}
	if n, err := strconv.Atoi(port); err == nil {
		e.Port = &spec.PublicationPort{Pinned: n}
	} else if port != "" {
		e.Port = &spec.PublicationPort{Auto: true}
	}
	return e
}

func assign(t *testing.T, identity spec.Ref, had Set, free func(Endpoint, int) bool, endpoints ...Endpoint) Set {
	t.Helper()
	got, err := Assign(identity, endpoints, had, within, Beside(""), free)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestEachEndpointGetsAPortOfItsOwn(t *testing.T) {
	got := assign(t, "web", nil, anyPort, published("page", "80", ""), published("admin", "90", "auto"), published("api", "70", "41235"), published("log", "60", ""))
	if got["api"] != (spec.PublicationRecord{Address: "127.0.0.1", Port: 41235, Mode: Pinned}) {
		t.Errorf("the pinned one is %v", got["api"])
	}
	seen := map[int]bool{}
	for name, mode := range map[string]string{"page": Derived, "admin": Auto, "log": Derived} {
		r := got[name]
		if r.Mode != mode || r.Port < within.From || r.Port > within.To || seen[r.Port] {
			t.Errorf("%s is %v beside %v", name, r, seen)
		}
		seen[r.Port] = true
	}
}

// TestADerivedPortStays: it follows from the identity, and what the deployment had counts first.
func TestADerivedPortStays(t *testing.T) {
	page, log := published("page", "80", ""), published("log", "60", "")
	first := assign(t, "web", nil, anyPort, page)
	if again := assign(t, "web", nil, anyPort, page); !reflect.DeepEqual(again, first) {
		t.Errorf("%v, then %v", first, again)
	}
	if other := assign(t, "shop", nil, anyPort, page); other["page"].Port == first["page"].Port {
		t.Errorf("two deployments start at one place: %v", other)
	}
	nothing := func(Endpoint, int) bool { return false } // its own program has the port
	if again := assign(t, "web", first, nothing, page); !reflect.DeepEqual(again, first) {
		t.Errorf("%v, then %v", first, again)
	}
	// An endpoint that comes later, with a name that sorts first, takes another port.
	if both := assign(t, "web", first, anyPort, page, log); both["page"] != first["page"] || both["log"].Port == first["page"].Port {
		t.Errorf("%v, then %v", first, both)
	}
	for name, had := range map[string]Set{
		"out of the range": {"page": {Address: "127.0.0.1", Port: 39999, Mode: Derived}},
		"above the range":  {"page": {Address: "127.0.0.1", Port: 40010, Mode: Derived}},
		"was pinned":       {"page": {Address: "127.0.0.1", Port: first["page"].Port + 1, Mode: Pinned}},
		"was auto":         {"page": {Address: "127.0.0.1", Port: first["page"].Port + 1, Mode: Auto}},
	} {
		if got := assign(t, "web", had, anyPort, page); !reflect.DeepEqual(got, first) {
			t.Errorf("%s: %v, want %v", name, got, first)
		}
	}
}

// TestTwoGuestPortsNeverGetOnePort: not where a document pins the port another endpoint had, not where two that shared
// a port of the guest no longer do, and not where one is chosen before another keeps its own.
func TestTwoGuestPortsNeverGetOnePort(t *testing.T) {
	at := func(port int) spec.PublicationRecord {
		return spec.PublicationRecord{Address: "127.0.0.1", Port: port, Mode: Derived}
	}
	page, admin := published("page", "80", ""), published("admin", "90", "")
	if got := assign(t, "web", Set{"page": at(40005)}, anyPort, page, published("api", "70", "40005")); got["api"].Port != 40005 || got["page"].Port == 40005 {
		t.Errorf("api pins the port page had: %v", got)
	}
	if got := assign(t, "web", Set{"page": at(40005), "admin": at(40005)}, anyPort, page, admin); got["admin"].Port != 40005 || got["page"].Port == 40005 {
		t.Errorf("they shared a port of the guest: %v", got)
	}
	chosen := assign(t, "web", nil, anyPort, admin)["admin"].Port
	if got := assign(t, "web", Set{"page": at(chosen)}, anyPort, admin, page); got["page"].Port != chosen || got["admin"].Port == chosen {
		t.Errorf("admin would be given the port of page: %v", got)
	}
}

// TestADeploymentHoldsWhatItStandsWithAndEachChoiceSince, a choice that is made again once.
func TestADeploymentHoldsWhatItStandsWithAndEachChoiceSince(t *testing.T) {
	at := func(port int) Set { return Set{"page": {Address: "127.0.0.1", Port: port, Mode: Derived}} }
	first := Held{At: at(1)}
	second := first.Beside(at(2))
	third := second.Beside(at(3)).Beside(at(2))
	if len(second.Next) != 1 || len(third.Next) != 2 {
		t.Errorf("%v, then %v", second, third)
	}
	for want, held := range map[string]Held{"map[1:true]": first, "map[1:true 2:true]": second, "map[1:true 2:true 3:true]": third} {
		others := Beside("")
		others.Hold("shop", held)
		if got := fmt.Sprint(others.port); got != want {
			t.Errorf("%s, want %s", got, want)
		}
	}
}

// TestASecondHolderIsRefused (D-PUB-2), at the address it binds. A port that is chosen is never one that another
// deployment has at any address, or that a document pins (D-PUB-3).
func TestASecondHolderIsRefused(t *testing.T) {
	first := assign(t, "web", nil, anyPort, published("page", "80", ""))["page"].Port
	at := func(in spec.Ref, address string, port int) Others {
		others := Beside("")
		others.Hold("shop", Held{In: in, Next: []Set{{"page": {Address: address, Port: port, Mode: Auto}}}})
		return others
	}
	pinned, open := published("page", "80", "41235"), published("open", "80", "")
	open.Address = "0.0.0.0"
	for name, c := range map[string]struct {
		others Others
		asks   []Endpoint
		stands Set
		want   string
	}{
		"one address":                       {at("", "127.0.0.1", 41235), []Endpoint{pinned}, nil, "web: shop holds 127.0.0.1:41235, which the endpoint page pins (D-PUB-2)"},
		"the second address of a port":      {at("", "0.0.0.0", 41235), []Endpoint{pinned, open}, nil, "web: shop holds 0.0.0.0:41235, which the endpoint page pins (D-PUB-2)"},
		"another address":                   {at("", "127.0.0.2", 41235), []Endpoint{pinned}, nil, "41235"},
		"in another deployment":             {at("on", "127.0.0.1", 41235), []Endpoint{pinned}, nil, "41235"},
		"a port that stays":                 {at("", "127.0.0.2", first), []Endpoint{published("page", "80", "")}, Set{"page": {Address: "127.0.0.1", Port: first, Mode: Derived}}, strconv.Itoa(first)},
		"a port that cannot stay":           {at("", "127.0.0.1", first), []Endpoint{published("page", "80", "")}, Set{"page": {Address: "127.0.0.1", Port: first, Mode: Derived}}, "another"},
		"a choice":                          {at("", "127.0.0.2", first), []Endpoint{published("page", "80", "")}, nil, "another"},
		"a choice inside, a holder outside": {at("on", "127.0.0.1", first), []Endpoint{published("page", "80", "auto")}, nil, "another"},
	} {
		got, err := Assign("web", c.asks, c.stands, within, c.others, anyPort)
		said := strconv.Itoa(got["page"].Port)
		if err != nil {
			said = err.Error()
		} else if c.want == "another" && got["page"].Port != first {
			said = "another"
		}
		if !strings.HasSuffix(said, c.want) || err != nil && !strings.Contains(said, "conflict") {
			t.Errorf("%s: %s, want %s", name, said, c.want)
		}
	}
	others := Beside("")
	others.Pin(first)
	if got, err := Assign("web", []Endpoint{published("page", "80", "")}, nil, within, others, anyPort); err != nil || got["page"].Port == first {
		t.Errorf("a port that a document pins: %v, %v", got, err)
	}
}

// TestTwoEndpointsNeverPinOnePort, when they have two ports of the guest. The same port of udp is another one.
func TestTwoEndpointsNeverPinOnePort(t *testing.T) {
	page, admin, udp, away := published("page", "80", "41235"), published("admin", "90", "41235"), published("voice", "80", "41235"), published("away", "70", "41235")
	udp.Transport, away.Address = "udp", "127.0.0.2"
	if got := assign(t, "web", nil, anyPort, page, published("same", "80", "41235"), udp, away); len(got) != 4 {
		t.Errorf("%v", got)
	}
	_, err := Assign("web", []Endpoint{page, admin}, nil, within, Beside(""), anyPort)
	if want := "web: the endpoints admin and page both pin 127.0.0.1:41235"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("%v, want %q", err, want)
	}
}

// TestTheAddressIsFoundOnce, before a port is asked for, and no longer than the call takes.
func TestTheAddressIsFoundOnce(t *testing.T) {
	e := published("page", "80", "")
	for address, want := range map[string]string{"127.0.0.1": "127.0.0.1", "::ffff:127.0.0.1": "127.0.0.1", "localhost": "127.0.0.1"} {
		e.Address = address
		if err := e.Resolve(t.Context()); err != nil || e.Address != want {
			t.Errorf("%s: %q, %v", address, e.Address, err)
		}
	}
	e.Address = "::1"
	if err := e.Resolve(t.Context()); status.Code(callerror.Answer(err)) != codes.InvalidArgument || !strings.Contains(err.Error(), "the endpoint page is published at ::1, and this host finds no IPv4 address for it: ") {
		t.Errorf("without an address of IPv4: %v", err)
	}
	over, end := context.WithCancel(t.Context())
	end()
	e.Address = "a.name.invalid"
	if err := e.Resolve(over); status.Code(callerror.Answer(err)) != codes.Canceled || !strings.Contains(err.Error(), "the address of the endpoint page: ") {
		t.Errorf("a call that is over: %v", err)
	}
	dns := net.DefaultResolver
	defer func() { net.DefaultResolver = dns }()
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		return nil, &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}
	}}
	if err := e.Resolve(t.Context()); status.Code(callerror.Answer(err)) != codes.Unavailable {
		t.Errorf("without a server of names: %v", err)
	}
	asked, answered := make(chan struct{}, 9), make(chan struct{})
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		asked <- struct{}{}
		select {
		case <-answered:
		case <-time.After(20 * time.Second):
			t.Error("a call that is over waits for the server of names")
		}
		return nil, &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}
	}}
	during, stop := context.WithCancel(t.Context())
	go func() { <-asked; stop() }()
	if err := e.Resolve(during); status.Code(callerror.Answer(err)) != codes.Canceled {
		t.Errorf("a call that ends during the lookup: %v", err)
	}
	close(answered)
}

func TestTheBodyHasThePortsInPlaceOfWhatIsWritten(t *testing.T) {
	written := spec.Opaque{"from": "web", "publish": map[string]any{"page": map[string]any{"port": "auto"}, "new": map[string]any{}}}
	set := Set{"page": {Address: "127.0.0.1", Port: 40001, Mode: Auto}}
	want := spec.Opaque{"from": "web", "publish": map[string]any{"page": map[string]any{"address": "127.0.0.1", "port": 40001}}}
	if got := set.In(written); !reflect.DeepEqual(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	if written["publish"].(map[string]any)["new"] == nil {
		t.Error("the body of the load has changed")
	}
	if got := (Set{}).In(written); !reflect.DeepEqual(got, spec.Opaque{"from": "web", "publish": map[string]any{}}) {
		t.Errorf("without a port: %v", got)
	}
	if got := (Set{}).In(spec.Opaque{"from": "web"}); !reflect.DeepEqual(got, spec.Opaque{"from": "web"}) {
		t.Errorf("one that publishes nothing: %v", got)
	}
	if got := set.In(nil); !reflect.DeepEqual(got, spec.Opaque{"publish": want["publish"]}) {
		t.Errorf("an empty body: %v", got)
	}
}

func TestAnAutoPortIsChosenEachTime(t *testing.T) {
	page := published("page", "80", "auto")
	first := assign(t, "web", nil, anyPort, page)
	next := assign(t, "web", first, func(_ Endpoint, port int) bool { return port != first["page"].Port }, page)
	if next["page"].Port == first["page"].Port || next["page"].Mode != Auto {
		t.Errorf("%v, then %v", first, next)
	}
}

// TestEndpointsOfOneGuestPortShareTheirPort (D-VAL-13), and the same port of another transport is another one.
func TestEndpointsOfOneGuestPortShareTheirPort(t *testing.T) {
	udp := published("voice", "80", "")
	udp.Transport = "udp"
	open := published("open", "80", "auto")
	open.Address = "0.0.0.0"
	asked := map[string]bool{}
	got := assign(t, "web", nil, func(e Endpoint, _ int) bool { asked[e.Address] = true; return true }, published("page", "80", ""), open, udp)
	if got["page"].Port != got["open"].Port || got["open"].Mode != Derived || got["open"].Address != "0.0.0.0" || got["voice"].Port == got["page"].Port {
		t.Errorf("%v", got)
	}
	if !asked["0.0.0.0"] || !asked["127.0.0.1"] {
		t.Errorf("asked whether it is free at %v", asked)
	}
	if got := assign(t, "web", nil, anyPort, published("page", "80", ""), published("api", "80", "41235")); got["page"].Port != 41235 || got["page"].Mode != Pinned {
		t.Errorf("beside a pinned one: %v", got)
	}
}

// TestTheRangeIsSearchedToItsEnds, and a range with no free port is an error.
func TestTheRangeIsSearchedToItsEnds(t *testing.T) {
	for only := within.From; only <= within.To; only++ {
		if got := assign(t, "web", nil, func(_ Endpoint, port int) bool { return port == only }, published("page", "80", "")); got["page"].Port != only {
			t.Errorf("only %d is free: %v", only, got)
		}
	}
	_, err := Assign("web", []Endpoint{published("page", "80", "")}, nil, within, Beside(""), func(Endpoint, int) bool { return false })
	if want := "web: no port from 40000 to 40009 is free for the endpoint page (D-PUB-3)"; err == nil || !strings.Contains(err.Error(), "unavailable") || !strings.Contains(err.Error(), want) {
		t.Errorf("%v, want %q", err, want)
	}
}

func TestAPortAProgramHasIsNotFree(t *testing.T) {
	tcp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tcp.Close() }()
	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = udp.Close() }()
	of := func(a net.Addr) int {
		_, port, _ := net.SplitHostPort(a.String())
		n, _ := strconv.Atoi(port)
		return n
	}
	e := published("page", "80", "")
	if Free(e, of(tcp.Addr())) {
		t.Error("the port of a tcp program is free")
	}
	everywhere := e
	everywhere.Address = "0.0.0.0"
	if Free(everywhere, of(tcp.Addr())) {
		t.Error("the port of a program at one address is free at all of them")
	}
	e.Transport = "udp"
	if Free(e, of(udp.LocalAddr())) {
		t.Error("the port of a udp program is free")
	}
	if err := tcp.Close(); err != nil {
		t.Fatal(err)
	}
	if e.Transport = "tcp"; !Free(e, of(tcp.Addr())) {
		t.Error("the port of a program that ended is not free")
	}
	if e.Address = "192.0.2.1"; !Free(e, of(tcp.Addr())) { // no address of this host: the driver says so
		t.Error("an address that is not here has its port taken")
	}
}

func TestAnAutoPortIsReachedOnlyWhileItRuns(t *testing.T) {
	set := Set{"page": {Address: "127.0.0.1", Port: 40001, Mode: Derived}, "admin": {Address: "0.0.0.0", Port: 40002, Mode: Auto}, "api": {Address: "127.0.0.1", Port: 80, Mode: Pinned}}
	if got, want := set.Reached(true), (spec.PublicationSet{"page": "127.0.0.1:40001", "admin": "0.0.0.0:40002", "api": "127.0.0.1:80"}); !reflect.DeepEqual(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	if got, want := set.Reached(false), (spec.PublicationSet{"page": "127.0.0.1:40001", "api": "127.0.0.1:80"}); !reflect.DeepEqual(got, want) {
		t.Errorf("stopped: %v, want %v", got, want)
	}
}
