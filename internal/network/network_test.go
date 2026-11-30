package network

import (
	"slices"
	"testing"
)

func TestIsManagedResolver(t *testing.T) {
	if !IsManagedResolver("# Managed by RouteKit. Do not edit manually.\nnameserver 10.0.25.28\n") {
		t.Fatal("expected managed resolver")
	}
	if IsManagedResolver("nameserver 10.0.25.28\n") {
		t.Fatal("unmarked resolver must not be managed")
	}
}

func TestParseDNSServersForInterface(t *testing.T) {
	out := `DNS configuration

resolver #1
  nameserver[0] : 172.20.10.1
  if_index : 19 (en1)

DNS configuration (for scoped queries)

resolver #1
  nameserver[0] : 10.0.25.28
  nameserver[1] : 10.0.25.29
  if_index : 45 (en14)
`
	got := parseDNSServersFor(out, "en14")
	want := []string{"10.0.25.28", "10.0.25.29"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := parseDNSServersFor(out, "en1"); !slices.Equal(got, []string{"172.20.10.1"}) {
		t.Fatalf("unexpected en1 servers: %v", got)
	}
}
