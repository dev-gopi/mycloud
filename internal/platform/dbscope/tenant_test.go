package dbscope

import (
	"errors"
	"testing"
)

func TestValidate(t *testing.T) {
	validUser := "f1a9c44a-bd09-4c31-b58d-809ac6c55c5b"
	validOrg := "292906f7-d3f4-4a29-88a2-702663486162"
	if err := Validate(validUser, validOrg); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	if err := Validate(validUser, ""); err != nil {
		t.Fatalf("Validate() with no organization error = %v", err)
	}
	if err := Validate("not-a-uuid", validOrg); !errors.Is(err, ErrInvalidTenantContext) {
		t.Fatalf("invalid user error = %v, want ErrInvalidTenantContext", err)
	}
	if err := Validate(validUser, "not-a-uuid"); !errors.Is(err, ErrInvalidTenantContext) {
		t.Fatalf("invalid organization error = %v, want ErrInvalidTenantContext", err)
	}
}
