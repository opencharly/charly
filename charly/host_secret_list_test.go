package main

import (
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// row sends one request of the plugin to core's host service.
func (c secretCaller) row(t *testing.T, method, request string) (string, error) {
	t.Helper()
	server, header := coreHostServerFor(c.key), c.header()
	if method == "list" {
		out, err := server.List(t.Context(), &pb.ListInput{List: []byte(request), HeaderJson: header})
		return string(out.GetList()), err
	}
	if method == "put" {
		out, err := server.Put(t.Context(), &pb.PutInput{Put: []byte(request), HeaderJson: header})
		return string(out.GetPut()), err
	}
	if method == "get" {
		out, err := server.Get(t.Context(), &pb.GetInput{Get: []byte(request), HeaderJson: header})
		return string(out.GetGet()), err
	}
	_, err := server.Delete(t.Context(), &pb.DeleteInput{Delete: []byte(request), HeaderJson: header})
	return "", err
}

// TestOnlyTheCommandListsTheSecrets (D-ROLE-7, D-PROTO-20): the names come in their order and without a value.
func TestOnlyTheCommandListsTheSecrets(t *testing.T) {
	k := &keyring{held: map[spec.Name]spec.Base64{}}
	selectsKeyring(t, k)
	vm, _, _, command, unlisted, _ := makesSecretCallers(t)
	const secrets = `{"store":"secret"}`
	if names, err := command.row(t, "list", secrets); err != nil || names != `{"name":[]}` {
		t.Errorf("a store without a secret answers %s, %v", names, err)
	}
	for _, name := range []spec.Name{"c", "a", "b"} {
		k.held[name] = "eA=="
	}
	if names, err := command.row(t, "list", secrets); err != nil || names != `{"name":["a","b","c"]}` {
		t.Errorf("the names are %s, %v", names, err)
	}
	for _, by := range []secretCaller{vm, unlisted} {
		if names, err := by.row(t, "list", secrets); status.Code(err) != codes.PermissionDenied || names != "" {
			t.Errorf("%s lists %s, %v", by.key, names, err)
		}
	}
	k.names = `{}`
	if names, err := command.row(t, "list", secrets); err != nil || names != `{"name":[]}` {
		t.Errorf("a keyring that answers no list answers %s, %v", names, err)
	}
	k.names = `{"name":["No Name"]}`
	if names, err := command.row(t, "list", secrets); status.Code(err) != codes.InvalidArgument || names != "" {
		t.Errorf("a keyring with a name that is none answers %s, %v", names, err)
	}
	k.fail = callerror.Answer(callerror.Errorf("unavailable", "the keyring is locked"))
	if names, err := command.row(t, "list", secrets); status.Code(err) != codes.Unavailable || names != "" {
		t.Errorf("a locked keyring answers %s, %v", names, err)
	}
}

// TestAnEmptySecretIsOne (D-PROTO-6): it is stored and given back, as any other is.
func TestAnEmptySecretIsOne(t *testing.T) {
	k := &keyring{held: map[spec.Name]spec.Base64{}}
	selectsKeyring(t, k)
	vm, _, _, _, _, _ := makesSecretCallers(t)
	if said, err := vm.row(t, "put", `{"key":"empty","secret":""}`); err != nil || said != `{"digest":"`+contentDigest(nil)+`"}` {
		t.Errorf("put answers %s, %v", said, err)
	}
	if _, stored := k.held["empty"]; !stored {
		t.Error("the keyring has no secret")
	}
	if said, err := vm.row(t, "get", `{"secret":"empty"}`); err != nil || said != `{"secret":""}` {
		t.Errorf("get answers %s, %v", said, err)
	}
}

// TestAPluginDeletesTheSecretItMade (D-ROLE-7, D-PROTO-20): and the command deletes any. Whoever stores a secret under
// the name next is its maker.
func TestAPluginDeletesTheSecretItMade(t *testing.T) {
	k := &keyring{held: map[spec.Name]spec.Base64{"by-hand": "aGFuZA==", "other": "eA=="}}
	selectsKeyring(t, k)
	vm, vmNext, pod, command, unlisted, _ := makesSecretCallers(t)
	if err := vm.put(t, "guest-key", "one"); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		by   secretCaller
		name string
		code codes.Code
	}{
		{pod, "guest-key", codes.PermissionDenied},
		{vm, "by-hand", codes.PermissionDenied},
		{unlisted, "guest-key", codes.PermissionDenied},
		{vmNext, "guest-key", codes.OK},
		{vm, "guest-key", codes.NotFound},
		{vm, "never", codes.NotFound},
		{command, "by-hand", codes.OK},
		{command, "by-hand", codes.NotFound},
	} {
		if _, err := step.by.row(t, "delete", `{"secret":"`+step.name+`"}`); status.Code(err) != step.code {
			t.Errorf("%s deletes %s: %v, want %s", step.by.key, step.name, err, step.code)
		}
	}
	if _, left := k.held["other"]; len(k.held) != 1 || !left {
		t.Errorf("the driver holds %v", k.held)
	}
	k.held["guest-key"] = "aGFuZA==" // by hand, with the program of the keyring
	if err := vm.put(t, "guest-key", "taken"); status.Code(err) != codes.PermissionDenied {
		t.Errorf("the plugin replaces what a person stored under the name it had: %v", err)
	}
}

// TestAPluginListsAndDeletesItsOwnRecords (D-PROTO-14, D-PROTO-20).
func TestAPluginListsAndDeletesItsOwnRecords(t *testing.T) {
	selectsKeyring(t, &keyring{})
	vm, vmNext, pod, _, _, _ := makesSecretCallers(t)
	for _, name := range []string{"b", "a"} {
		if _, err := coreHostServerFor(vm.key).Put(t.Context(), &pb.PutInput{Put: []byte(`{"record":{},"key":"` + name + `"}`), HeaderJson: vm.header()}); err != nil {
			t.Fatal(err)
		}
	}
	for _, step := range []struct {
		by                     secretCaller
		method, request, names string
		code                   codes.Code
	}{
		{vmNext, "list", `{"store":"record"}`, `{"name":["a","b"]}`, codes.OK},
		{pod, "list", `{"store":"record"}`, `{"name":[]}`, codes.OK},
		{pod, "delete", `{"record":"a"}`, "", codes.NotFound},
		{vm, "delete", `{"record":"a"}`, "", codes.OK},
		{vm, "list", `{"store":"record"}`, `{"name":["b"]}`, codes.OK},
	} {
		if names, err := step.by.row(t, step.method, step.request); status.Code(err) != step.code || names != step.names {
			t.Errorf("%s, %s %s: %s, %v; want %s, %s", step.by.key, step.method, step.request, names, err, step.names, step.code)
		}
	}
}
