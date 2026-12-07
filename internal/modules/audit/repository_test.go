package audit

import (
	"testing"
	"time"
)

func TestEncodeDecodeCursorRoundTrip(t *testing.T) {
	want := pageCursor{
		OccurredAt: time.Date(2026, time.December, 7, 10, 30, 45, 123456789, time.UTC),
		ID:         "292906f7-d3f4-4a29-88a2-702663486162",
	}
	token, err := encodeCursor(want)
	if err != nil {
		t.Fatalf("encodeCursor() error = %v", err)
	}
	got, err := decodeCursor(token)
	if err != nil {
		t.Fatalf("decodeCursor() error = %v", err)
	}
	if !got.OccurredAt.Equal(want.OccurredAt) || got.ID != want.ID {
		t.Fatalf("decoded cursor = %+v, want %+v", got, want)
	}
}

func TestDecodeCursorRejectsMalformedTokens(t *testing.T) {
	for _, token := range []string{"", "not-base64", "e30", string(make([]byte, 513))} {
		t.Run(token, func(t *testing.T) {
			if _, err := decodeCursor(token); err == nil {
				t.Fatalf("decodeCursor(%q) unexpectedly succeeded", token)
			}
		})
	}
}

func TestEncodeCursorRejectsInvalidValues(t *testing.T) {
	cases := []pageCursor{
		{OccurredAt: time.Now().UTC(), ID: "not-a-uuid"},
		{ID: "292906f7-d3f4-4a29-88a2-702663486162"},
	}
	for _, item := range cases {
		if _, err := encodeCursor(item); err == nil {
			t.Fatalf("encodeCursor(%+v) unexpectedly succeeded", item)
		}
	}
}
