package network

import (
	"reflect"
	"testing"
)

func TestParseDNSAddresses(t *testing.T) {
	input := "DNS configuration\n  nameserver[0] : fe80::14f2:87ff:fec2:764%en1\n  nameserver[1] : 10.0.25.28\n  nameserver[2] : 10.0.25.29\n10.0.25.28\nnot-an-ip\n"
	want := []string{"10.0.25.28", "10.0.25.29"}
	if got := parseDNSAddresses(input); !reflect.DeepEqual(got, want) {
		t.Fatalf("parseDNSAddresses() = %#v, want %#v", got, want)
	}
}
