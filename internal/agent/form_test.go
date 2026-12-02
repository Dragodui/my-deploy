package agent

import "testing"

func TestParsePortsRoundTrip(t *testing.T) {
	ports, err := ParsePorts(" 8080:80, 5433:5432 ,")
	if err != nil {
		t.Fatal(err)
	}
	if got := FormatPorts(ports); got != "8080:80, 5433:5432" {
		t.Fatalf("got %q", got)
	}
	for _, bad := range []string{"80", "a:80", "80:0", "70000:80"} {
		if _, err := ParsePorts(bad); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}
}

func TestParseEnv(t *testing.T) {
	env := ParseEnv("A=1, B = two=2, junk")
	if len(env) != 2 || env["A"] != "1" || env["B"] != "two=2" {
		t.Fatalf("got %v", env)
	}
	if ParseEnv("  ") != nil {
		t.Fatal("expected nil for empty input")
	}
}
