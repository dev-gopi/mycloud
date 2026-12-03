package tenancy

import (
	"errors"
	"testing"
)

func TestValidateNameAndSlug(t *testing.T) {
	name, slug, err := validateNameAndSlug("  My Cloud  ", "my-cloud")
	if err != nil {
		t.Fatalf("validateNameAndSlug returned error: %v", err)
	}
	if name != "My Cloud" || slug != "my-cloud" {
		t.Fatalf("unexpected normalized values: name=%q slug=%q", name, slug)
	}
}

func TestValidateNameAndSlugRejectsInvalidValues(t *testing.T) {
	cases := []struct {
		name string
		slug string
	}{
		{"", "valid"},
		{"Valid name", "Uppercase"},
		{"Valid name", "has spaces"},
		{"Valid name", "-leading"},
		{"Valid name", "trailing-"},
		{"Valid\nname", "valid"},
	}
	for _, tc := range cases {
		t.Run(tc.name+"/"+tc.slug, func(t *testing.T) {
			_, _, err := validateNameAndSlug(tc.name, tc.slug)
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("error = %v, want ErrInvalidInput", err)
			}
		})
	}
}

func TestNormalizePage(t *testing.T) {
	size, token, err := normalizePage(0, "")
	if err != nil {
		t.Fatalf("normalizePage returned error: %v", err)
	}
	if size != defaultPageSize || token != "" {
		t.Fatalf("unexpected page defaults: size=%d token=%q", size, token)
	}

	validCursor := "f1a9c44a-bd09-4c31-b58d-809ac6c55c5b"
	size, token, err = normalizePage(25, validCursor)
	if err != nil {
		t.Fatalf("normalizePage returned error: %v", err)
	}
	if size != 25 || token != validCursor {
		t.Fatalf("unexpected page values: size=%d token=%q", size, token)
	}
}

func TestNormalizePageRejectsInvalidValues(t *testing.T) {
	cases := []struct {
		pageSize  int
		pageToken string
	}{
		{-1, ""},
		{101, ""},
		{10, "not-a-uuid"},
	}
	for _, tc := range cases {
		if _, _, err := normalizePage(tc.pageSize, tc.pageToken); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("normalizePage(%d, %q) error = %v, want ErrInvalidInput", tc.pageSize, tc.pageToken, err)
		}
	}
}

func TestIsUUID(t *testing.T) {
	if !IsUUID("f1a9c44a-bd09-4c31-b58d-809ac6c55c5b") {
		t.Fatal("expected valid UUID to pass")
	}
	if IsUUID("f1a9c44a-bd09-4c31-b58d-809ac6c55c5z") {
		t.Fatal("expected invalid UUID to fail")
	}
}
