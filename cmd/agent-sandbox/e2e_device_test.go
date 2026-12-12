package main

import (
	"os"
	"strings"
	"testing"
)

// ============================================================================
// E2E tests for device access (--device / filesystem.devices)
// ============================================================================

// openKVM opens /dev/kvm read-write inside the sandbox, as QEMU does.
const openKVM = ": <> /dev/kvm"

func Test_Sandbox_Hides_Device_When_Not_Requested(t *testing.T) {
	t.Parallel()
	requireHostKVM(t)

	c := NewCLITester(t)

	_, _, code := c.Run("test", "-e", "/dev/kvm")
	if code == 0 {
		t.Error("expected /dev/kvm to be absent without --device")
	}
}

func Test_Sandbox_Opens_Device_When_Device_Flag_Is_Set(t *testing.T) {
	t.Parallel()
	requireHostKVM(t)

	c := NewCLITester(t)

	_, stderr, code := c.Run("--device", "/dev/kvm", "sh", "-c", openKVM)
	if code != 0 {
		t.Fatalf("expected /dev/kvm to open with --device, got exit %d\nstderr: %s", code, stderr)
	}
}

// An rw bind is mounted nodev: the node is visible but cannot be opened. This
// is why devices need their own option.
func Test_Sandbox_Blocks_Device_When_Only_Rw_Is_Set(t *testing.T) {
	t.Parallel()
	requireHostKVM(t)

	c := NewCLITester(t)

	_, _, code := c.Run("--rw", "/dev/kvm", "sh", "-c", openKVM)
	if code == 0 {
		t.Error("expected /dev/kvm to be unusable with --rw only")
	}
}

func Test_Sandbox_Opens_Device_When_Config_Lists_It(t *testing.T) {
	t.Parallel()
	requireHostKVM(t)

	c := NewCLITester(t)
	c.WriteFile(".agent-sandbox.jsonc", `{"filesystem": {"devices": ["/dev/kvm"]}}`)

	_, stderr, code := c.Run("sh", "-c", openKVM)
	if code != 0 {
		t.Fatalf("expected /dev/kvm to open with filesystem.devices, got exit %d\nstderr: %s", code, stderr)
	}
}

func Test_Sandbox_Skips_Device_When_Path_Is_Missing(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)

	_, stderr, code := c.Run("--device", "/dev/agent-sandbox-missing", "true")
	if code != 0 {
		t.Fatalf("expected a missing device to be skipped, got exit %d\nstderr: %s", code, stderr)
	}
}

func Test_Sandbox_Rejects_Device_When_Path_Is_Outside_Dev(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)

	_, stderr, code := c.Run("--device", "/tmp", "true")
	if code == 0 {
		t.Fatal("expected --device outside /dev to fail")
	}

	if !strings.Contains(stderr, "under /dev/") {
		t.Errorf("expected error about /dev, got: %s", stderr)
	}
}

// requireHostKVM skips the test unless the current user can open /dev/kvm on
// the host; without that, no sandbox setting can grant access.
func requireHostKVM(t *testing.T) {
	t.Helper()

	f, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("/dev/kvm not usable on host: %v", err)
	}

	_ = f.Close()
}
