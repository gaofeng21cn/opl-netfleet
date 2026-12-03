package main

import (
	"os/exec"
	"strings"
	"testing"
)

func TestUnknownSubcommandExitsNonZero(t *testing.T) {
	bin := t.TempDir() + "/netfleetd"
	build := exec.Command("go", "build", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build netfleetd failed: %v\n%s", err, out)
	}
	cmd := exec.Command(bin, "status")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected non-zero exit for unknown top-level command, output=%s", out)
	}
	if !strings.Contains(string(out), `unknown command "status"`) {
		t.Fatalf("expected helpful error hint, got: %s", out)
	}
}
