package quotas

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestNormalizeResourceRequestsSortsAndValidates(t *testing.T) {
	got, err := NormalizeResourceRequests([]ResourceRequest{
		{ResourceKey: "compute.vcpu", Quantity: 2},
		{ResourceKey: "compute.instances", Quantity: 1},
	})
	if err != nil {
		t.Fatalf("NormalizeResourceRequests() error = %v", err)
	}
	want := []ResourceRequest{
		{ResourceKey: "compute.instances", Quantity: 1},
		{ResourceKey: "compute.vcpu", Quantity: 2},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("NormalizeResourceRequests() = %#v, want %#v", got, want)
	}
}

func TestNormalizeResourceRequestsRejectsDuplicatesAndInvalidQuantities(t *testing.T) {
	tests := []struct {
		name  string
		items []ResourceRequest
	}{
		{name: "duplicate", items: []ResourceRequest{{ResourceKey: "compute.vcpu", Quantity: 1}, {ResourceKey: "compute.vcpu", Quantity: 2}}},
		{name: "zero", items: []ResourceRequest{{ResourceKey: "compute.vcpu", Quantity: 0}}},
		{name: "negative", items: []ResourceRequest{{ResourceKey: "compute.vcpu", Quantity: -1}}},
		{name: "malformed key", items: []ResourceRequest{{ResourceKey: "Compute.VCPU", Quantity: 1}}},
		{name: "empty", items: nil},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := NormalizeResourceRequests(test.items); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("NormalizeResourceRequests() error = %v, want ErrInvalidInput", err)
			}
		})
	}
}

func TestValidateScope(t *testing.T) {
	validUser := "09508517-0e16-494c-8a70-6e9ed8b613c6"
	validOrg := "292906f7-d3f4-4a29-88a2-702663486162"
	validProject := "a5306326-8ea0-4463-be50-df663301e025"
	if err := ValidateScope(validUser, validOrg, validProject); err != nil {
		t.Fatalf("ValidateScope() valid scope error = %v", err)
	}
	if err := ValidateScope(validUser, validOrg, "not-a-uuid"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("ValidateScope() malformed project error = %v", err)
	}
}

func TestValidateReservationTTL(t *testing.T) {
	for _, ttl := range []time.Duration{MinReservationTTL, DefaultReservationTTL, MaxReservationTTL} {
		if err := ValidateReservationTTL(ttl); err != nil {
			t.Fatalf("ValidateReservationTTL(%s) error = %v", ttl, err)
		}
	}
	for _, ttl := range []time.Duration{0, MinReservationTTL - time.Nanosecond, MaxReservationTTL + time.Nanosecond} {
		if err := ValidateReservationTTL(ttl); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("ValidateReservationTTL(%s) error = %v, want ErrInvalidInput", ttl, err)
		}
	}
}

func TestValidateIdempotencyKey(t *testing.T) {
	if err := ValidateIdempotencyKey("create-vm-00000001"); err != nil {
		t.Fatalf("valid idempotency key error = %v", err)
	}
	for _, key := range []string{"", "short", "bad key 123", "bad/characters-1"} {
		if err := ValidateIdempotencyKey(key); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("ValidateIdempotencyKey(%q) error = %v, want ErrInvalidInput", key, err)
		}
	}
}

func TestRemainingCapacity(t *testing.T) {
	tests := []struct {
		name      string
		limit     int64
		allocated int64
		reserved  int64
		want      int64
		wantOK    bool
	}{
		{name: "remaining", limit: 10, allocated: 3, reserved: 2, want: 5, wantOK: true},
		{name: "exactly exhausted", limit: 10, allocated: 4, reserved: 6, want: 0, wantOK: true},
		{name: "allocated above limit", limit: 3, allocated: 4, reserved: 0, wantOK: false},
		{name: "reserved above remaining", limit: 5, allocated: 3, reserved: 3, wantOK: false},
		{name: "negative counter", limit: 5, allocated: -1, reserved: 0, wantOK: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, ok := remainingCapacity(test.limit, test.allocated, test.reserved)
			if got != test.want || ok != test.wantOK {
				t.Fatalf("remainingCapacity() = (%d, %v), want (%d, %v)", got, ok, test.want, test.wantOK)
			}
		})
	}
}
