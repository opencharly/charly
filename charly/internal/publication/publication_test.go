package publication

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"reflect"
	"slices"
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

func assign(t *testing.T, identity spec.Ref, had records, free func(Endpoint, int) bool, endpoints ...Endpoint) records {
	t.Helper()
	got, err := Assign(identity, endpoints, tcp(had), within, Others{}, free)
	if err != nil {
		t.Fatal(err)
	}
	return byName(got)
}

// records are ports of this host by the name of their endpoint.
type records map[string]spec.PublicationRecord

// tcp are the records as ports of tcp.
func tcp(r records) Set {
	out := Set{}
	for name, one := range r {
		out[Place{Endpoint: name, Transport: "tcp", Address: one.Address, Port: one.Port}] = one
	}
	return out
}

func byName(s Set) records {
	out := records{}
	for p, r := range s {
		out[p.Endpoint] = r
	}
	return out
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
	for name, had := range map[string]records{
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

// TestASharedPortStaysWhenAnotherEndpointJoins, also one whose name comes first.
func TestASharedPortStaysWhenAnotherEndpointJoins(t *testing.T) {
	stands := records{"zeta": {Address: "127.0.0.1", Port: 40005, Mode: Derived}}
	if got := assign(t, "web", stands, anyPort, published("zeta", "80", ""), published("alpha", "80", "")); got["zeta"].Port != 40005 || got["alpha"].Port != 40005 {
		t.Errorf("%v", got)
	}
}

// TestTwoGuestPortsNeverGetOnePort: not where a document pins the port another endpoint had, not where two that shared
// a port of the guest no longer do, and not where one is chosen before another keeps its own.
func TestTwoGuestPortsNeverGetOnePort(t *testing.T) {
	at := func(port int) spec.PublicationRecord {
		return spec.PublicationRecord{Address: "127.0.0.1", Port: port, Mode: Derived}
	}
	page, admin := published("page", "80", ""), published("admin", "90", "")
	if got := assign(t, "web", records{"page": at(40005)}, anyPort, page, published("api", "70", "40005")); got["api"].Port != 40005 || got["page"].Port == 40005 {
		t.Errorf("api pins the port page had: %v", got)
	}
	if got := assign(t, "web", records{"page": at(40005), "admin": at(40005)}, anyPort, page, admin); got["admin"].Port != 40005 || got["page"].Port == 40005 {
		t.Errorf("they shared a port of the guest: %v", got)
	}
	chosen := assign(t, "web", nil, anyPort, admin)["admin"].Port
	if got := assign(t, "web", records{"page": at(chosen)}, anyPort, admin, page); got["page"].Port != chosen || got["admin"].Port == chosen {
		t.Errorf("admin would be given the port of page: %v", got)
	}
}

// TestAPortOfAnotherDeploymentIsNeverChosen, at whatever address that one has it (D-PUB-3). A port the deployment has
// already stays, and so does one that its document pins.
func TestAPortOfAnotherDeploymentIsNeverChosen(t *testing.T) {
	first := assign(t, "web", nil, anyPort, published("page", "80", ""))
	port := first["page"].Port
	others := Others{}
	others.Hold("api", tcp(records{"admin": {Address: "127.0.0.2", Port: port, Mode: Auto}}), false)
	for _, c := range []struct {
		written string
		stands  records
		stays   bool
	}{{"", nil, false}, {"auto", nil, false}, {"", first, true}, {strconv.Itoa(port), nil, true}} {
		got, err := Assign("web", []Endpoint{published("page", "80", c.written)}, tcp(c.stands), within, others, anyPort)
		if err != nil || (byName(got)["page"].Port == port) != c.stays {
			t.Errorf("%q beside %v: %v, %v", c.written, c.stands, got, err)
		}
	}
}

// TestASecondHolderIsRefused, and named (D-PUB-2): of one that runs in the same place and has the address and the port. A
// derived port is another one then.
func TestASecondHolderIsRefused(t *testing.T) {
	const port = 40005
	pins := strconv.Itoa(port)
	page, elsewhere := published("page", "80", pins), published("also", "80", pins)
	elsewhere.Address = "127.0.0.2"
	stood := Set{} // under names that no document need have any more
	for name, e := range map[string]Endpoint{"was": page, "too": elsewhere} {
		e.Name = name
		stood[e.on(port)] = spec.PublicationRecord{Mode: Derived}
	}
	for name, c := range map[string]struct {
		has     Place
		mode    string
		stopped bool
		refused string
	}{
		"a pinned one":           {Place{Address: "127.0.0.1", Transport: "tcp"}, Pinned, false, "page pins 127.0.0.1:40005"},
		"a derived one":          {Place{Address: "127.0.0.1", Transport: "tcp"}, Derived, false, "page pins 127.0.0.1:40005"},
		"an auto one":            {Place{Address: "127.0.0.1", Transport: "tcp"}, Auto, false, "page pins 127.0.0.1:40005"},
		"at the other address":   {Place{Address: "127.0.0.2", Transport: "tcp"}, Derived, false, "also pins 127.0.0.2:40005"},
		"at every address":       {Place{Address: "0.0.0.0", Transport: "tcp"}, Pinned, false, " pins 127.0.0."},
		"of udp":                 {Place{Address: "127.0.0.1", Transport: "udp"}, Derived, false, ""},
		"at none of the two":     {Place{Address: "127.0.0.3", Transport: "tcp"}, Derived, false, ""},
		"inside another one":     {Place{Address: "127.0.0.1", Transport: "tcp", Around: "blog"}, Derived, false, ""},
		"of one that is stopped": {Place{Address: "127.0.0.1", Transport: "tcp"}, Derived, true, ""},
	} {
		c.has.Port = port
		others := Others{port: {{By: "blog"}}} // whose document pins it, and that has it not
		others.Hold("api", Set{c.has: {Mode: c.mode}}, c.stopped)
		got, err := Assign("web", []Endpoint{page, elsewhere}, nil, within, others, anyPort)
		if refused := err != nil; refused != (c.refused != "") || refused && (status.Code(callerror.Answer(err)) != codes.Aborted || !strings.Contains(err.Error(), c.refused) || !strings.Contains(err.Error(), "web: the endpoint ") || !strings.Contains(err.Error(), ":40005, which api has")) {
			t.Errorf("%s: %v, %v", name, got, err)
		}
		derived := []Endpoint{published("was", "80", ""), published("too", "80", "")}
		derived[1].Address = "127.0.0.2"
		if got, err := Assign("web", derived, stood, within, others, anyPort); err != nil || (byName(got)["was"].Port == port) != (c.refused == "") {
			t.Errorf("%s, a derived one: %v, %v", name, got, err)
		}
		if got := others.Got(stood); (len(got) > 0) != (c.refused != "") || len(got) > 0 && !strings.HasPrefix(got[0], "api has got the port 40005 of the endpoint ") {
			t.Errorf("%s, a start: %v", name, got)
		}
	}
}

// TestEachPlaceIsHeldForItself, and read from the state as it was: what was chosen at one is not forgotten for another.
func TestEachPlaceIsHeldForItself(t *testing.T) {
	held := Set{}
	for name, change := range map[string]func(*Place){
		"the first":              func(*Place) {},
		"of another endpoint":    func(p *Place) { p.Endpoint = "admin" },
		"of udp":                 func(p *Place) { p.Transport = "udp" },
		"at another address":     func(p *Place) { p.Address = "db.shop" },
		"at another port":        func(p *Place) { p.Port = 41001 },
		"inside another place":   func(p *Place) { p.Around = "shop.db" },
		"at an address with a :": func(p *Place) { p.Address = "::1" },
	} {
		p, had := Place{Endpoint: "page", Address: "127.0.0.1", Port: 41000, Transport: "tcp"}, len(held)
		change(&p)
		one := Set{p: {Address: p.Address, Port: p.Port, Mode: Pinned}}
		held = held.And(one)
		if len(held) != had+1 || !reflect.DeepEqual(held.And(one), held) {
			t.Errorf("%s: %v", name, held)
		}
	}
	var read Set
	raw, err := json.Marshal(held)
	if err == nil {
		err = json.Unmarshal(raw, &read)
	}
	if err != nil || !reflect.DeepEqual(read, held) {
		t.Errorf("%s is read as %v, %v", raw, read, err)
	}
	for _, text := range []string{"page", "page tcp", "page tcp 127.0.0.1", "page tcp 127.0.0.1:http"} {
		if err := json.Unmarshal([]byte(`{"`+text+`":{}}`), &read); err == nil || !strings.Contains(err.Error(), text) {
			t.Errorf("%s: %v", text, err)
		}
	}
}

// TestNoReadMissesAPortThatIsSettled (D-CONC-1): a realization of a stopped deployment ends while another reads its state,
// in each order that the writes of the one and the reads of the other can have.
func TestNoReadMissesAPortThatIsSettled(t *testing.T) {
	const port = 41000
	stopped := true
	state := map[spec.Name]Set{}
	choice := Choice{Ports: tcp(records{"page": {Address: "127.0.0.1", Port: port, Mode: Auto}}), Write: func(name spec.Name, set Set) error {
		state[name] = set
		return nil
	}}
	writes := []func(){
		func() { state, stopped = map[spec.Name]Set{Chosen: choice.Ports}, true },
		func() { _ = choice.Stand() },
		func() { stopped = false },
		func() { _ = choice.Done() },
	}
	for first := 1; first <= len(writes); first++ {
		for second := first; second <= len(writes); second++ {
			for third := second; third <= len(writes); third++ {
				done, reads, at := 0, 0, []int{first, second, third}
				until := func() {
					for ; done < at[reads]; done++ {
						writes[done]()
					}
					reads++
				}
				others := Others{}
				if err := others.Of("api", func(name spec.Name) (Set, error) { until(); return state[name], nil }, func() (bool, error) { until(); return stopped, nil }); err != nil {
					t.Fatal(err)
				}
				if !slices.Contains(others[port], Holder{"api", false, Auto, Place{Endpoint: "page", Transport: "tcp", Address: "127.0.0.1", Port: port}}) {
					t.Errorf("reads after %v of the writes: the port is there: %v", at, others)
				}
			}
		}
	}
}

// TestAStateThatCannotBeReadIsNoFreePort, whichever part of it.
func TestAStateThatCannotBeReadIsNoFreePort(t *testing.T) {
	broken := errors.New("broken")
	for _, part := range []spec.Name{Chosen, Record, "stopped"} {
		others := Others{}
		err := others.Of("api", func(name spec.Name) (Set, error) {
			if name == part {
				return nil, broken
			}
			return nil, nil
		}, func() (bool, error) {
			if part == "stopped" {
				return false, broken
			}
			return false, nil
		})
		if !errors.Is(err, broken) {
			t.Errorf("%s: %v", part, err)
		}
	}
}

// TestAChoiceOfNoPortWritesNothing: a deployment without a published endpoint has no such record.
func TestAChoiceOfNoPortWritesNothing(t *testing.T) {
	if err := errors.Join(Choice{}.GiveUp(), Choice{}.Stand(), Choice{}.Done()); err != nil {
		t.Error(err)
	}
}

// TestAPortOfAStoppedDeploymentIsChosenLast, when it is an `auto` port that nobody else has (D-PUB-3).
func TestAPortOfAStoppedDeploymentIsChosenLast(t *testing.T) {
	two := spec.PortRange{From: 41000, To: 41001}
	place := func(port int, mode string) Set {
		return tcp(records{"page": {Address: "127.0.0.1", Port: port, Mode: mode}})
	}
	for name, c := range map[string]struct {
		hold func(Others)
		want int
	}{
		"another port is free": {func(o Others) { o.Hold("api", place(41000, Auto), true) }, 41001},
		"no other port is": {func(o Others) {
			o.Hold("api", place(41000, Auto), true)
			o.Hold("api", place(41001, Derived), true)
		}, 41000},
		"one that runs has it": {func(o Others) {
			o.Hold("api", place(41000, Auto), false)
			o.Hold("api", place(41000, Auto), true)
			o.Hold("api", place(41001, Pinned), true)
		}, 0},
	} {
		others := Others{}
		c.hold(others)
		for _, identity := range []spec.Ref{"web", "app", "shop", "other"} { // from each end of the range
			got, err := Assign(identity, []Endpoint{published("page", "80", "")}, nil, two, others, anyPort)
			if byName(got)["page"].Port != c.want || (err != nil) != (c.want == 0) {
				t.Errorf("%s, %s: %v, %v", name, identity, got, err)
			}
		}
	}
}

// TestADeploymentHasNoPortThatAnotherWasGiven: an `auto` port that core has given to another one, and no other.
func TestADeploymentHasNoPortThatAnotherWasGiven(t *testing.T) {
	of := func(by spec.Ref, mode string) Holder {
		return Holder{By: by, Mode: mode}
	}
	given := func(mode string) Others { return Others{41000: {of("blog", Pinned), of("shop", mode)}} }
	left := of("shop", Auto)
	left.Stopped = true
	for _, c := range []struct {
		mode   string
		others Others
		got    int
	}{
		{Auto, given(Auto), 1},
		{Auto, given(Derived), 1},
		{Auto, given(Pinned), 0},
		{Auto, Others{41000: {left}}, 0},
		{Auto, Others{41001: {of("shop", Auto)}}, 0},
		{Derived, given(Auto), 0},
		{Pinned, given(Auto), 0},
	} {
		got := c.others.Got(tcp(records{"page": {Address: "127.0.0.1", Port: 41000, Mode: c.mode}, "stays": {Address: "127.0.0.1", Port: 45000, Mode: Auto}}))
		if len(got) != c.got || c.got == 1 && got[0] != "shop has got the port 41000 of the endpoint page" {
			t.Errorf("%s beside %v: %v", c.mode, c.others, got)
		}
	}
	two := Others{41000: {of("shop", Auto)}, 45000: {of("blog", Derived)}}
	if got := two.Got(tcp(records{"a": {Port: 41000, Mode: Auto}, "b": {Port: 45000, Mode: Auto}})); len(got) != 2 {
		t.Errorf("not every holder is named: %v", got)
	}
}

// TestTwoEndpointsNeverPinOnePort, when they have two ports of the guest. The same port of udp is another one.
func TestTwoEndpointsNeverPinOnePort(t *testing.T) {
	page, admin, udp, away := published("page", "80", "41235"), published("admin", "90", "41235"), published("voice", "80", "41235"), published("away", "70", "41235")
	udp.Transport, away.Address = "udp", "127.0.0.2"
	if got := assign(t, "web", nil, anyPort, page, published("same", "80", "41235"), udp, away); len(got) != 4 {
		t.Errorf("%v", got)
	}
	for want, at := range map[string][2]string{ // of page and admin
		"127.0.0.1:41235": {"127.0.0.1", "127.0.0.1"},
		"0.0.0.0:41235":   {"0.0.0.0", "127.0.0.1"},
		"127.0.0.2:41235": {"127.0.0.2", "0.0.0.0"},
	} {
		page.Address, admin.Address = at[0], at[1]
		_, err := Assign("web", []Endpoint{page, admin}, nil, within, Others{}, anyPort)
		if want = "web: the endpoints admin and page both pin " + want; err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v, want %q", err, want)
		}
	}
}

// TestTheAddressIsFoundOnce, before a port is asked for, and no longer than the call takes.
func TestTheAddressIsFoundOnce(t *testing.T) {
	e := published("page", "80", "")
	for address, want := range map[string]string{"127.0.0.1": "127.0.0.1", "::ffff:127.0.0.1": "127.0.0.1", "localhost": "127.0.0.1"} {
		e.Address = address
		if err := e.Resolve(t.Context(), net.DefaultResolver); err != nil || e.Address != want {
			t.Errorf("%s: %q, %v", address, e.Address, err)
		}
	}
	e.Address = "::1"
	if err := e.Resolve(t.Context(), net.DefaultResolver); status.Code(callerror.Answer(err)) != codes.InvalidArgument || !strings.Contains(err.Error(), "the endpoint page is published at ::1, and this host finds no IPv4 address for it: ") {
		t.Errorf("without an address of IPv4: %v", err)
	}
	over, end := context.WithCancel(t.Context())
	end()
	e.Address = "a.name.invalid"
	if err := e.Resolve(over, net.DefaultResolver); status.Code(callerror.Answer(err)) != codes.Canceled || !strings.Contains(err.Error(), "the address of the endpoint page: ") {
		t.Errorf("a call that is over: %v", err)
	}
	refusing := &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		return nil, &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}
	}}
	if err := e.Resolve(t.Context(), refusing); status.Code(callerror.Answer(err)) != codes.Unavailable {
		t.Errorf("without a server of names: %v", err)
	}
	e.Address = "a..name"
	if err := e.Resolve(t.Context(), refusing); status.Code(callerror.Answer(err)) != codes.InvalidArgument {
		t.Errorf("a name that cannot be one: %v", err)
	}
	e.Address = "a.name.invalid"
	late := &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		return nil, os.ErrDeadlineExceeded
	}}
	if err := e.Resolve(t.Context(), late); status.Code(callerror.Answer(err)) != codes.Unavailable {
		t.Errorf("a server of names that does not answer in time: %v", err)
	}
	asked, answered := make(chan struct{}, 9), make(chan struct{})
	waiting := &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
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
	if err := e.Resolve(during, waiting); status.Code(callerror.Answer(err)) != codes.Canceled {
		t.Errorf("a call that ends during the lookup: %v", err)
	}
	close(answered)
}

func TestTheBodyHasThePortsInPlaceOfWhatIsWritten(t *testing.T) {
	written := spec.Opaque{"from": "web", "publish": map[string]any{"page": map[string]any{"port": "auto"}, "new": map[string]any{}}}
	set := tcp(records{"page": {Address: "127.0.0.1", Port: 40001, Mode: Auto}})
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
	_, err := Assign("web", []Endpoint{published("page", "80", "")}, nil, within, Others{}, func(Endpoint, int) bool { return false })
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
	if tcp, err = net.Listen("tcp", tcp.Addr().String()); err != nil {
		t.Errorf("the question keeps the port: %v", err)
	}
	if e.Address = "192.0.2.1"; !Free(e, of(tcp.Addr())) { // no address of this host: the driver says so
		t.Error("an address that is not here has its port taken")
	}
}

func TestAnAutoPortIsReachedOnlyWhileItRuns(t *testing.T) {
	set := tcp(records{"page": {Address: "127.0.0.1", Port: 40001, Mode: Derived}, "admin": {Address: "0.0.0.0", Port: 40002, Mode: Auto}, "api": {Address: "127.0.0.1", Port: 80, Mode: Pinned}})
	if got, want := set.Reached(true), (spec.PublicationSet{"page": "127.0.0.1:40001", "admin": "0.0.0.0:40002", "api": "127.0.0.1:80"}); !reflect.DeepEqual(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	if got, want := set.Reached(false), (spec.PublicationSet{"page": "127.0.0.1:40001", "api": "127.0.0.1:80"}); !reflect.DeepEqual(got, want) {
		t.Errorf("stopped: %v, want %v", got, want)
	}
}
