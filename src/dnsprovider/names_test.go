package dnsprovider

import (
	"slices"
	"testing"
)

func TestNamesAreSortedCopiesAndIsNameChecksExactIDs(t *testing.T) {
	names := Names()
	if len(names) == 0 || !slices.IsSorted(names) {
		t.Fatalf("Names() is empty or unsorted: %v", names)
	}
	if !IsName("cloudflare") || !IsName("route53") || IsName("manual") || IsName("Cloudflare") {
		t.Fatal("IsName did not enforce the supported provider identifiers")
	}
	names[0] = "changed"
	if Names()[0] == "changed" {
		t.Fatal("Names returned the mutable package list")
	}
}
