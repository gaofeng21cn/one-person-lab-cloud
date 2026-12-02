package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"opl-cloud/services/cloud-composition/composition"
)

func TestRunBinaryVersionJSON(t *testing.T) {
	code, raw := captureRunBinaryStdout(t, []string{"version", "--json"})
	if code != 0 {
		t.Fatalf("version --json exit code=%d", code)
	}
	var identity map[string]string
	if err := json.Unmarshal([]byte(raw), &identity); err != nil {
		t.Fatalf("version JSON: %v", err)
	}
	for _, field := range []string{"version", "buildType", "goos", "goarch"} {
		if strings.TrimSpace(identity[field]) == "" {
			t.Fatalf("version JSON field %q=%q", field, identity[field])
		}
	}
	if _, ok := identity["sha"]; !ok {
		t.Fatal("version JSON is missing the sha field")
	}
	if identity["goos"] != runtime.GOOS || identity["goarch"] != runtime.GOARCH {
		t.Fatalf("runtime identity=%v", identity)
	}
}

func TestRunBinaryVersionTextAndInvalidFlags(t *testing.T) {
	code, output := captureRunBinaryStdout(t, []string{"version"})
	if code != 0 {
		t.Fatalf("version exit code=%d", code)
	}
	for _, field := range []string{"version=", "sha=", "buildType=", "goos=" + runtime.GOOS, "goarch=" + runtime.GOARCH} {
		if !strings.Contains(output, field) {
			t.Fatalf("version output=%q missing %q", output, field)
		}
	}
	if code := runBinary("opl-cloud", []string{"version", "--unknown"}); code != 2 {
		t.Fatalf("invalid version flag exit code=%d, want 2", code)
	}
}

func captureRunBinaryStdout(t *testing.T, args []string) (int, string) {
	t.Helper()
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatalf("create stdout pipe: %v", err)
	}
	previous := os.Stdout
	os.Stdout = write
	code := runBinary("opl-cloud", args)
	_ = write.Close()
	os.Stdout = previous
	output, err := io.ReadAll(read)
	_ = read.Close()
	if err != nil {
		t.Fatalf("read stdout: %v", err)
	}
	return code, string(output)
}

func TestAllContractOwnersAreRegisteredInSingleBinary(t *testing.T) {
	topology, err := composition.Load("../../deploy/portable/opl-cloud-owner-topology.json")
	if err != nil {
		t.Fatalf("Load topology: %v", err)
	}
	if len(allModules) != len(topology.Processes) {
		t.Fatalf("allModules has %d entries, contract declares %d processes", len(allModules), len(topology.Processes))
	}
	if len(binaryDispatch) != len(topology.Processes) {
		t.Fatalf("binaryDispatch has %d entries, contract declares %d processes", len(binaryDispatch), len(topology.Processes))
	}
	for _, process := range topology.Processes {
		if allModules[process.Service] == nil {
			t.Fatalf("missing allModules entry for declared service %q", process.Service)
		}
		binaryName := filepath.Base(process.Binary)
		if binaryDispatch[binaryName] == nil {
			t.Fatalf("missing binaryDispatch entry for declared binary %q (%s)", binaryName, process.Service)
		}
	}
}
