package metering

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestValidateQuantityPreservesExactDecimalValues(t *testing.T) {
	tests := []struct {
		name      string
		value     string
		allowZero bool
		wantErr   bool
	}{
		{name: "integer", value: "1024", wantErr: false},
		{name: "fraction", value: "0.000001", wantErr: false},
		{name: "zero gauge", value: "0", allowZero: true, wantErr: false},
		{name: "zero counter", value: "0", wantErr: true},
		{name: "negative", value: "-1", allowZero: true, wantErr: true},
		{name: "exponent", value: "1e3", wantErr: true},
		{name: "too many decimals", value: "1.0000001", wantErr: true},
		{name: "too many integer digits", value: "1234567890123456789", wantErr: true},
		{name: "leading zero", value: "01", wantErr: true},
		{name: "empty", value: "", wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateQuantity(test.value, test.allowZero)
			if (err != nil) != test.wantErr {
				t.Fatalf("ValidateQuantity(%q) error = %v, wantErr=%v", test.value, err, test.wantErr)
			}
		})
	}
}

func TestValidateEventPeriod(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name      string
		kind      string
		start     time.Time
		end       time.Time
		wantError bool
	}{
		{name: "gauge point", kind: MeasurementGauge, start: now.Add(-time.Minute), end: now.Add(-time.Minute)},
		{name: "counter window", kind: MeasurementCounter, start: now.Add(-time.Minute), end: now},
		{name: "gauge window rejected", kind: MeasurementGauge, start: now.Add(-time.Minute), end: now, wantError: true},
		{name: "counter zero window rejected", kind: MeasurementCounter, start: now, end: now, wantError: true},
		{name: "counter over 24 hours", kind: MeasurementCounter, start: now.Add(-25 * time.Hour), end: now, wantError: true},
		{name: "future observation rejected", kind: MeasurementGauge, start: now.Add(6 * time.Minute), end: now.Add(6 * time.Minute), wantError: true},
		{name: "unknown type", kind: "unknown", start: now, end: now, wantError: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateEventPeriod(test.kind, test.start, test.end, now)
			if (err != nil) != test.wantError {
				t.Fatalf("ValidateEventPeriod error = %v, wantErr=%v", err, test.wantError)
			}
		})
	}
}

func TestNormalizeMetadataRequiresBoundedJSONObjects(t *testing.T) {
	if got, err := NormalizeMetadata(nil); err != nil || string(got) != `{}` {
		t.Fatalf("empty metadata = %s, error=%v; want {}", got, err)
	}
	for _, invalid := range [][]byte{[]byte(`[]`), []byte(`null`), []byte(`"text"`), []byte(`{invalid}`)} {
		if _, err := NormalizeMetadata(invalid); err == nil {
			t.Fatalf("NormalizeMetadata(%s) unexpectedly succeeded", invalid)
		}
	}
	oversized := make([]byte, MaxMetadataBytes+1)
	for i := range oversized {
		oversized[i] = ' '
	}
	if _, err := NormalizeMetadata(oversized); err == nil {
		t.Fatal("oversized metadata unexpectedly succeeded")
	}
	if _, err := NormalizeMetadata([]byte(`{"region":"west","attempt":2}`)); err != nil {
		t.Fatalf("valid object metadata rejected: %v", err)
	}
	tooManyProperties := make([]string, MaxMetadataProperties+1)
	for i := range tooManyProperties {
		tooManyProperties[i] = `"k` + strconv.Itoa(i) + `":1`
	}
	if _, err := NormalizeMetadata([]byte("{" + strings.Join(tooManyProperties, ",") + "}")); err == nil {
		t.Fatal("metadata exceeding the property cap unexpectedly succeeded")
	}
}

func TestValidateHourlyRangeRequiresUTCAlignedBoundaries(t *testing.T) {
	start := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	if err := ValidateHourlyRange(start, start.Add(24*time.Hour)); err != nil {
		t.Fatalf("valid 24-hour range rejected: %v", err)
	}
	if err := ValidateHourlyRange(start.Add(time.Minute), start.Add(time.Hour)); err == nil {
		t.Fatal("non-hour-aligned range unexpectedly accepted")
	}
	if err := ValidateHourlyRange(start, start.Add(MaxHourlyRange+time.Hour)); err == nil {
		t.Fatal("range exceeding 31 days unexpectedly accepted")
	}
}
