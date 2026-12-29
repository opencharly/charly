package publication

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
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

func assign(t *testing.T, identity spec.Ref, had Set, free func(Endpoint, int) bool, endpoints ...Endpoint) Set {
	t.Helper()
	got, err := Assign(identity, "", endpoints, had, within, NewOthers(), free)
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

// TestASharedPortStaysWhenAnotherEndpointJoins, also one whose name comes first.
func TestASharedPortStaysWhenAnotherEndpointJoins(t *testing.T) {
	stands := Set{"zeta": {Address: "127.0.0.1", Port: 40005, Mode: Derived}}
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

// TestAPortOfAnotherDeploymentIsNeverChosen, at whatever address and place that one has it (D-PUB-3): one that it holds, and
// a pinned or a derived one while it is stopped too. A port the deployment has already stays, and so does one that its
// document pins.
func TestAPortOfAnotherDeploymentIsNeverChosen(t *testing.T) {
	first := assign(t, "web", nil, anyPort, published("page", "80", ""))
	port := first["page"].Port
	at := func(mode string) Set { return Set{"admin": {Address: "127.0.0.2", Port: port, Mode: mode}} }
	for name, c := range map[string]struct {
		others Others
		chosen bool
	}{
		"held":                                   {beside(t, another{by: "api", holds: at(Auto), counts: true}), false},
		"held elsewhere":                         {beside(t, another{by: "api", inside: "a", holds: at(Auto), counts: true}), false},
		"held, and that is over":                 {beside(t, another{by: "api", holds: at(Auto)}), true},
		"derived, and stopped":                   {beside(t, another{by: "api", takes: at(Derived)}), false},
		"derived, and one of an attempt is held": {beside(t, another{by: "api", takes: at(Derived), holds: Set{"admin": {Address: "127.0.0.2", Port: 45000, Mode: Pinned}}, counts: true}), false},
		"pinned, and stopped":                    {beside(t, another{by: "api", takes: at(Pinned)}), false},
		"auto, and stopped":                      {beside(t, another{by: "api", takes: at(Auto)}), true},
		"held by one that never ran":             {beside(t, another{by: "api", holds: at(Derived)}), true},
	} {
		for _, own := range []struct {
			written string
			stands  Set
			stays   bool
		}{{"", nil, false}, {"auto", nil, false}, {"", first, true}, {strconv.Itoa(port), nil, true}} {
			got, err := Assign("web", "", []Endpoint{published("page", "80", own.written)}, own.stands, within, c.others, anyPort)
			if err != nil || (got["page"].Port == port) != (c.chosen || own.stays) {
				t.Errorf("%s: %q beside %v: %v, %v", name, own.written, own.stands, got, err)
			}
		}
	}
	kept := NewOthers()
	kept.Keep(port) // by a document
	if got, err := Assign("web", "", []Endpoint{published("page", "80", "")}, nil, within, kept, anyPort); err != nil || got["page"].Port == port {
		t.Errorf("a document pins it: %v, %v", got, err)
	}
	for _, written := range []string{"", strconv.Itoa(port)} { // which alone is no holder
		if got, err := Assign("web", "", []Endpoint{published("page", "80", written)}, first, within, kept, anyPort); err != nil || got["page"].Port != port {
			t.Errorf("a document pins what %q has: %v, %v", written, got, err)
		}
	}
}

// TestASecondHolderIsRefused of an address and port that another deployment holds, however that one got it (D-PUB-2). The
// error names every holder (D-HW-8). A derived port is no pin, so it is chosen anew.
func TestASecondHolderIsRefused(t *testing.T) {
	const port = 40005
	page, elsewhere := published("page", "80", strconv.Itoa(port)), published("also", "80", strconv.Itoa(port))
	elsewhere.Address = "127.0.0.2"
	stood := Set{"was": {Address: "127.0.0.1", Port: port, Mode: Derived}, "too": {Address: "127.0.0.2", Port: port, Mode: Derived}}
	at := func(address, mode string) Set { return Set{"admin": {Address: address, Port: port, Mode: mode}} }
	for name, c := range map[string]struct {
		others          []another
		refused, holder string
	}{
		"a pinned one":           {[]another{{by: "api", holds: at("127.0.0.1", Pinned), counts: true}}, "page pins 127.0.0.1", "api has"},
		"a derived one":          {[]another{{by: "api", holds: at("127.0.0.1", Derived), counts: true}}, "page pins 127.0.0.1", "api has"},
		"an auto one":            {[]another{{by: "api", holds: at("127.0.0.1", Auto), counts: true}}, "page pins 127.0.0.1", "api has"},
		"at the other address":   {[]another{{by: "api", holds: at("127.0.0.2", Derived), counts: true}}, "also pins 127.0.0.2", "api has"},
		"at every address":       {[]another{{by: "api", holds: at("0.0.0.0", Pinned), counts: true}}, " pins 127.0.0.", "api has"},
		"at none of the two":     {[]another{{by: "api", holds: at("127.0.0.3", Derived), counts: true}}, "", ""},
		"with other addresses":   {[]another{{by: "api", inside: "a", holds: at("127.0.0.1", Derived), counts: true}}, "", ""},
		"of one that has ended":  {[]another{{by: "api", holds: at("127.0.0.1", Derived)}}, "", ""},
		"of one that is stopped": {[]another{{by: "api", takes: at("127.0.0.1", Derived)}}, "", ""},
		"of two at one each":     {[]another{{by: "shop", holds: at("0.0.0.0", Auto), counts: true}, {by: "api", holds: Set{"a": {Address: "127.0.0.1", Port: port}, "b": {Address: "0.0.0.0", Port: port}}, counts: true}}, " pins 127.0.0.", "api and shop have"},
	} {
		others := beside(t, c.others...)
		others.Keep(port) // a document of one that has it not
		got, err := Assign("web", "", []Endpoint{page, elsewhere}, nil, within, others, anyPort)
		if refused := err != nil; refused != (c.refused != "") || refused && (status.Code(callerror.Answer(err)) != codes.Aborted || !strings.Contains(err.Error(), c.refused) || !strings.Contains(err.Error(), "web: the endpoint ") || !strings.Contains(err.Error(), ":40005, which "+c.holder)) {
			t.Errorf("%s: %v, %v", name, got, err)
		}
		derived := []Endpoint{published("was", "80", ""), published("too", "80", "")}
		derived[1].Address = "127.0.0.2"
		if got, err := Assign("web", "", derived, stood, within, others, anyPort); err != nil || (got["was"].Port == port) != (c.refused == "") {
			t.Errorf("%s, a derived one: %v, %v", name, got, err)
		}
		if got := others.Got("", stood); (len(got) > 0) != (c.refused != "") || len(got) > 0 && (!strings.HasPrefix(got[0], c.holder+" 127.0.0.") || !strings.HasSuffix(got[0], ":40005")) {
			t.Errorf("%s, a start: %v", name, got)
		}
	}
	inside := beside(t, another{by: "api", inside: "a", holds: at("127.0.0.1", Pinned), counts: true})
	if got, err := Assign("web", "a", []Endpoint{page}, nil, within, inside, anyPort); err == nil {
		t.Errorf("inside one deployment: %v", got)
	}
	if got := inside.Got("a", stood); len(got) != 1 {
		t.Errorf("a start inside one deployment: %v", got)
	}
	third := published("third", "70", "40006") // each conflict is said, and not only the first
	two := beside(t, another{by: "api", holds: at("127.0.0.1", Pinned), counts: true}, another{by: "shop", holds: Set{"a": {Address: "127.0.0.1", Port: 40006}}, counts: true})
	if _, err := Assign("web", "", []Endpoint{page, third}, nil, within, two, anyPort); err == nil || !strings.Contains(err.Error(), "web: the endpoint page pins 127.0.0.1:40005, which api has, and the endpoint third pins 127.0.0.1:40006, which shop has (D-PUB-2)") {
		t.Errorf("two conflicts: %v", err)
	}
	every, udp := page, elsewhere
	every.Address, udp.Transport = "0.0.0.0", "udp"
	others := beside(t, another{by: "api", holds: at("127.0.0.2", Pinned), counts: true})
	for _, e := range []Endpoint{every, udp} {
		if got, err := Assign("web", "", []Endpoint{e}, nil, within, others, anyPort); err == nil {
			t.Errorf("%s at %s: %v", e.Transport, e.Address, got)
		}
	}
	// A holder is named once, also when it holds the port twice: its former revision may still run at the other address.
	twice := beside(t, another{by: "api", holds: Set{"a": {Address: "0.0.0.0", Port: port}, "b": {Address: "127.0.0.1", Port: port}}, counts: true})
	if _, err := Assign("web", "", []Endpoint{page}, nil, within, twice, anyPort); err == nil || !strings.Contains(err.Error(), "which api has (D-PUB-2)") {
		t.Errorf("a holder of both: %v", err)
	}
	if got := beside(t, another{by: "api", holds: Set{"a": {Address: "0.0.0.0", Port: port}}, counts: true}).Got("", stood); len(got) != 2 {
		t.Errorf("not every port that is gone is named: %v", got)
	}
}

// another is a deployment beside the one that chooses: what it holds inside another one or on this host, which counts or
// not, and what a start of it takes.
type another struct {
	by, inside   spec.Ref
	holds, takes Set
	counts       bool
}

func beside(t *testing.T, all ...another) Others {
	t.Helper()
	others := NewOthers()
	for _, a := range all {
		held := Held{}.And(a.by, a.inside, a.holds)
		state := map[spec.Name]any{Chosen: held.Ports, Places: held.Place, Claims: a.takes}
		if err := others.Of(a.by, stateOf(state), func() bool { return a.counts }); err != nil {
			t.Fatal(err)
		}
	}
	return others
}

func counts() bool { return true }

// stateOf reads the records of a deployment as core does.
func stateOf(records map[spec.Name]any) func(name spec.Name, into any) error {
	return func(name spec.Name, into any) error {
		raw, err := json.Marshal(records[name])
		if err != nil {
			return err
		}
		return json.Unmarshal(raw, into)
	}
}

// TestWhatIsHeldIsHeldAtItsAddress, port and place: what was chosen at one is not forgotten for another.
func TestWhatIsHeldIsHeldAtItsAddress(t *testing.T) {
	held, want := Held{}, map[string]spec.GrantKey{}
	for _, one := range []spec.PublicationRecord{{Address: "127.0.0.1", Port: 41000}, {Address: "127.0.0.2", Port: 41000}, {Address: "127.0.0.1", Port: 41001}} {
		for _, around := range []spec.Ref{"", "a"} { // one address inside another deployment is not that of this host
			had := len(held.Ports)
			held = held.And("web", around, Set{"page": one})
			if len(held.Ports) != had+1 || len(held.Place) != had+1 || !reflect.DeepEqual(held.And("web", around, Set{"also": one}), held) {
				t.Errorf("%v inside %q: %v", one, around, held)
			}
			for name := range held.Ports {
				if _, before := want[name]; !before {
					want[name] = spec.GrantKey{Identity: cmp.Or(around, "web")} // "web" is on this host
				}
			}
		}
	}
	if !reflect.DeepEqual(held.Place, want) {
		t.Errorf("the places of the holds: %v, want %v", held.Place, want)
	}
	others := NewOthers()
	if err := others.Of("web", stateOf(map[spec.Name]any{Chosen: held.Ports, Places: held.Place}), counts); err != nil {
		t.Fatal(err)
	}
	here := map[spec.Ref]int{}
	for _, around := range []spec.Ref{"", "a", "b", "web"} { // inside b it has no port, nor inside itself
		for _, address := range []string{"127.0.0.1", "127.0.0.2"} {
			here[around] += len(others.at(around, address, 41000)) + len(others.at(around, address, 41001))
		}
	}
	if want := (map[spec.Ref]int{"": 3, "a": 3, "b": 0, "web": 0}); !reflect.DeepEqual(here, want) {
		t.Errorf("the ports held at each place: %v, want %v", here, want)
	}
	others = NewOthers() // it has just been stopped
	if err := others.Of("web", stateOf(map[spec.Name]any{Chosen: held.Ports}), counts); err != nil || others.taken(41001) {
		t.Errorf("a hold that has ended is here: %v, %v", others, err)
	}
	if left := NewOthers().Left("web", Held{Ports: held.Ports}); len(left.Ports) != 0 {
		t.Errorf("what has no place is held: %v", left)
	}
}

// TestNoReadMissesAPortThatStays (D-CONC-1): a deployment comes to stand with its derived port and is stopped, which ends
// its hold, while another reads its state. Whichever comes first, the port is none to choose.
func TestNoReadMissesAPortThatStays(t *testing.T) {
	const port = 41000
	ports := Set{"page": {Address: "127.0.0.1", Port: port, Mode: Derived}}
	held := Held{}.And("api", "", ports)
	for ended := range 4 { // before which of the three reads the hold ends
		state := map[spec.Name]any{Chosen: held.Ports, Places: held.Place, Claims: Set{}}
		others, reads := NewOthers(), 0
		if err := others.Of("api", func(name spec.Name, into any) error {
			if reads == ended {
				state = map[spec.Name]any{Chosen: Set{}, Places: map[string]spec.GrantKey{}, Claims: ports}
			}
			reads++
			return stateOf(state)(name, into)
		}, counts); err != nil {
			t.Fatal(err)
		}
		if !others.taken(port) {
			t.Errorf("the hold ends before read %d: the port is there: %v", ended, others)
		}
	}
}

// TestAStateThatCannotBeReadIsNoFreePort, whichever part of it.
func TestAStateThatCannotBeReadIsNoFreePort(t *testing.T) {
	broken := errors.New("broken")
	for _, part := range []spec.Name{Chosen, Places, Claims} {
		others := NewOthers()
		err := others.Of("api", func(name spec.Name, _ any) error {
			if name == part {
				return broken
			}
			return nil
		}, counts)
		if !errors.Is(err, broken) {
			t.Errorf("%s: %v", part, err)
		}
	}
}

// TestAChoiceOfNoPortWritesNothing: a deployment without a published endpoint has no such record.
func TestAChoiceOfNoPortWritesNothing(t *testing.T) {
	if err := errors.Join(Choice{}.GiveUp(), Choice{}.Ask(), Choice{}.Stand(), Choice{}.Done()); err != nil {
		t.Error(err)
	}
}

// TestAChoiceSaysWhatIsHeld: what was held before when it is given up, and only its own ports when it is done. Before the
// driver is asked, what a start takes is written first, and after it what it stands with: a step that cannot be written
// leaves too much held, and never too little.
func TestAChoiceSaysWhatIsHeld(t *testing.T) {
	c := Choice{Ports: Set{"ports": {}}, Before: Set{"before": {}}, Then: Set{"then": {}}, Sure: Set{"sure": {}}, Claims: Set{"claims": {}}}
	broken := errors.New("broken")
	for step, want := range map[string]struct {
		does  func(Choice) error
		wrote string
	}{
		"given up":  {Choice.GiveUp, "publication-chosen before"},
		"asked":     {Choice.Ask, "publication-claims claims, publication sure"},
		"it stands": {Choice.Stand, "publication-last ports, publication ports, publication-claims then"},
		"done":      {Choice.Done, "publication-chosen then"},
	} {
		all := strings.Split(want.wrote, ", ")
		for fails := range len(all) + 1 {
			var wrote []string
			c.Write = func(name spec.Name, set Set) error {
				wrote = append(wrote, string(name)+" "+strings.Join(slices.Collect(maps.Keys(set)), " "))
				if len(wrote) == fails {
					return broken
				}
				return nil
			}
			until := all[:cmp.Or(fails, len(all))]
			if err := want.does(c); errors.Is(err, broken) != (fails > 0) || !slices.Equal(wrote, until) {
				t.Errorf("%s, the write %d fails: %v, wrote %q, want %q", step, fails, err, wrote, until)
			}
		}
	}
}

// TestAHoldKeepsTheStrongerWish of the two that want one port, in either order.
func TestAHoldKeepsTheStrongerWish(t *testing.T) {
	of := func(mode string) Set { return Set{"page": {Address: "127.0.0.1", Port: 41000, Mode: mode}} }
	modes := []string{Pinned, Derived, Auto}
	for i, a := range modes {
		for j, b := range modes {
			held := Held{}.And("app", "", of(a)).And("app", "", of(b))
			for _, r := range held.Ports {
				if len(held.Ports) != 1 || r.Mode != modes[min(i, j)] {
					t.Errorf("%s and %s: %v", a, b, held.Ports)
				}
			}
		}
	}
}

// TestSameIsWhatBothSay of an endpoint: its address and its port.
func TestSameIsWhatBothSay(t *testing.T) {
	was := Set{"page": {Address: "127.0.0.1", Port: 41000, Mode: Derived}, "moved": {Address: "127.0.0.1", Port: 41001}, "port": {Address: "127.0.0.1", Port: 41002}, "gone": {Address: "127.0.0.1", Port: 41003}}
	is := Set{"page": {Address: "127.0.0.1", Port: 41000, Mode: Pinned}, "moved": {Address: "127.0.0.2", Port: 41001}, "port": {Address: "127.0.0.1", Port: 41004}, "new": {Address: "127.0.0.1", Port: 41003}}
	if got := was.Same(is); !reflect.DeepEqual(got, Set{"page": was["page"]}) {
		t.Errorf("%v", got)
	}
	if got := Set(nil).Same(is); got == nil || len(got) != 0 {
		t.Errorf("of none: %#v", got)
	}
}

// TestOnePortIsNotBoundTwice: endpoints that share a port of the guest have one port here (D-VAL-13), at two addresses
// only where neither has the other.
func TestOnePortIsNotBoundTwice(t *testing.T) {
	for second, refused := range map[string]bool{"0.0.0.0": true, "127.0.0.1": false, "127.0.0.2": false} {
		page, other := published("page", "80", ""), published("other", "80", "auto")
		other.Address = second
		_, err := Assign("web", "", []Endpoint{page, other}, nil, spec.PortRange{From: 40000, To: 40009}, NewOthers(), anyPort)
		if refused != (err != nil) || refused && (status.Code(callerror.Answer(err)) != codes.InvalidArgument || !strings.Contains(err.Error(), "web: the endpoints page and other share one port of the guest, and nobody can bind their one port at 127.0.0.1 and at 0.0.0.0 (D-VAL-13)")) {
			t.Errorf("at %s: %v", second, err)
		}
	}
}

// TestOnlyTheHolderOfAWantedPortIsAsked whether its hold counts: that asks a driver.
func TestOnlyTheHolderOfAWantedPortIsAsked(t *testing.T) {
	asked := map[int]int{}
	others := NewOthers()
	for port := 41000; port < 41005; port++ {
		held := Held{}.And("api", map[int]spec.Ref{41004: "a"}[port], Set{"page": {Address: "127.0.0.1", Port: port, Mode: Auto}})
		if err := others.Of("api", stateOf(map[spec.Name]any{Chosen: held.Ports, Places: held.Place}), func() bool { asked[port]++; return false }); err != nil {
			t.Fatal(err)
		}
	}
	mine := Held{}.And("web", "", Set{"page": {Address: "127.0.0.1", Port: 41000}, "admin": {Address: "127.0.0.2", Port: 41003}, "far": {Address: "127.0.0.1", Port: 41004}})
	if left := others.Left("web", mine); !reflect.DeepEqual(left.Ports, mine.Ports) || !reflect.DeepEqual(asked, map[int]int{41000: 1}) { // at its address and place
		t.Errorf("left %v, asked %v", left, asked)
	}
	clear(asked)
	if got, err := Assign("web", "", []Endpoint{published("page", "80", "41003")}, nil, within, others, anyPort); err != nil || got["page"].Port != 41003 || !reflect.DeepEqual(asked, map[int]int{41003: 1}) {
		t.Errorf("%v, %v, asked %v", got, err, asked)
	}
}

// TestAnotherHasGotWhatIsHeld: that is held no more, at the place where it was held, wherever the deployment is by now.
func TestAnotherHasGotWhatIsHeld(t *testing.T) {
	const port = 41000
	at := func(port int) Set { return Set{"page": {Address: "127.0.0.1", Port: port, Mode: Auto}} }
	for name, c := range map[string]struct {
		mine, theirs spec.Ref
		counts, left bool
	}{
		"on this host":              {"", "", true, false},
		"in one deployment":         {"a", "a", true, false},
		"mine is in another":        {"a", "", true, true},
		"theirs is in another":      {"", "a", true, true},
		"one that has ended had it": {"", "", false, true},
	} {
		others := beside(t, another{by: "blog", inside: c.theirs, holds: at(port), counts: c.counts})
		free := Held{}.And("web", c.mine, at(port+1))
		held := free.And("web", c.mine, at(port))
		want := free.Ports
		if c.left {
			want = held.Ports
		}
		if left := others.Left("web", held); !reflect.DeepEqual(left.Ports, want) || !reflect.DeepEqual(left.Place, held.Place) || len(held.Ports) != 2 {
			t.Errorf("%s: left %v of %v", name, left, held)
		}
	}
}

// TestTwoEndpointsNeverPinOnePort, when they have two ports of the guest. The same port of udp is another one.
func TestTwoEndpointsNeverPinOnePort(t *testing.T) {
	page, admin, udp, away, next := published("page", "80", "41235"), published("admin", "90", "41235"), published("voice", "80", "41235"), published("away", "70", "41235"), published("next", "60", "41236")
	udp.Transport, away.Address = "udp", "127.0.0.2"
	if got := assign(t, "web", nil, anyPort, page, published("same", "80", "41235"), udp, away, next); len(got) != 5 {
		t.Errorf("%v", got)
	}
	for want, at := range map[string][2]string{ // of page and admin
		"127.0.0.1:41235": {"127.0.0.1", "127.0.0.1"},
		"0.0.0.0:41235":   {"0.0.0.0", "127.0.0.1"},
		"127.0.0.2:41235": {"127.0.0.2", "0.0.0.0"},
	} {
		page.Address, admin.Address = at[0], at[1]
		_, err := Assign("web", "", []Endpoint{page, admin}, nil, within, NewOthers(), anyPort)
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

// TestAnAddressInsideAnotherDeploymentIsWrittenAsOne: a name there is not looked up, so two names of one address would
// hide a second holder (D-PUB-2).
func TestAnAddressInsideAnotherDeploymentIsWrittenAsOne(t *testing.T) {
	e := published("page", "80", "")
	for address, want := range map[string]string{"127.0.0.1": "127.0.0.1", "0.0.0.0": "0.0.0.0", "::ffff:127.0.0.1": "", "localhost": "", "127.1": "", "::1": ""} {
		e.Address = address
		err := e.Inside("a")
		if want != "" && (err != nil || e.Address != want) {
			t.Errorf("%s: %q, %v", address, e.Address, err)
		}
		if want == "" && (status.Code(callerror.Answer(err)) != codes.InvalidArgument || !strings.Contains(err.Error(), "the endpoint page is published at "+address+" inside a, ") || e.Address != address) {
			t.Errorf("%s: %q, %v", address, e.Address, err)
		}
	}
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
	open.Address = "127.0.0.2"
	asked := map[string]bool{}
	got := assign(t, "web", nil, func(e Endpoint, _ int) bool { asked[e.Address] = true; return true }, published("page", "80", ""), open, udp)
	if got["page"].Port != got["open"].Port || got["open"].Mode != Derived || got["open"].Address != "127.0.0.2" || got["voice"].Port == got["page"].Port {
		t.Errorf("%v", got)
	}
	if !asked["127.0.0.2"] || !asked["127.0.0.1"] {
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
	_, err := Assign("web", "", []Endpoint{published("page", "80", "")}, nil, within, NewOthers(), func(Endpoint, int) bool { return false })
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
	set := Set{"page": {Address: "127.0.0.1", Port: 40001, Mode: Derived}, "admin": {Address: "0.0.0.0", Port: 40002, Mode: Auto}, "api": {Address: "127.0.0.1", Port: 80, Mode: Pinned}}
	if got, want := set.Reached(true), (spec.PublicationSet{"page": "127.0.0.1:40001", "admin": "0.0.0.0:40002", "api": "127.0.0.1:80"}); !reflect.DeepEqual(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	if got, want := set.Reached(false), (spec.PublicationSet{"page": "127.0.0.1:40001", "api": "127.0.0.1:80"}); !reflect.DeepEqual(got, want) {
		t.Errorf("stopped: %v, want %v", got, want)
	}
}
