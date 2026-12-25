package cashier

import "testing"

func TestInfo(t *testing.T) {
	info := Info()

	if info.Name != "cashier-go" {
		t.Fatalf("expected package name %q, got %q", "cashier-go", info.Name)
	}
	if info.PHPReference != "laravel/cashier" {
		t.Fatalf("expected PHP reference %q, got %q", "laravel/cashier", info.PHPReference)
	}
	if info.Target != "laravel-go" {
		t.Fatalf("expected target %q, got %q", "laravel-go", info.Target)
	}
	if info.Version == "" {
		t.Fatal("expected non-empty version")
	}
}
