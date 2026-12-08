package images

import "testing"

func TestValidateCreate(t *testing.T) {
	valid := CreateInput{Name: "Ubuntu 24.04 LTS", Slug: "ubuntu-24-04-lts", Description: "General purpose server image"}
	if err := ValidateCreate(valid); err != nil {
		t.Fatalf("valid image metadata rejected: %v", err)
	}
	invalid := valid
	invalid.Slug = "../ubuntu"
	if err := ValidateCreate(invalid); err == nil {
		t.Fatal("path-like image slug was accepted")
	}
}

func TestValidateRegisterVersion(t *testing.T) {
	valid := RegisterVersionInput{
		Version: "v1.0.0", Format: FormatQCOW2, Architecture: "x86_64",
		MinimumDiskGiB: 20, SizeBytes: 1024, SHA256Digest: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	}
	if err := ValidateRegisterVersion(valid); err != nil {
		t.Fatalf("valid image version rejected: %v", err)
	}
	valid.Architecture = "x86"
	if err := ValidateRegisterVersion(valid); err == nil {
		t.Fatal("unsupported architecture was accepted")
	}
}

func TestValidateStatusTransition(t *testing.T) {
	if err := ValidateStatusTransition(VersionDraft, VersionPublished); err != nil {
		t.Fatalf("draft to published rejected: %v", err)
	}
	if err := ValidateStatusTransition(VersionPublished, VersionDraft); err == nil {
		t.Fatal("published version was allowed to return to draft")
	}
	if err := ValidateStatusTransition(VersionDeprecated, VersionPublished); err == nil {
		t.Fatal("deprecated version was allowed to be republished")
	}
}
