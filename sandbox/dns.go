//go:build linux

package sandbox

import (
	"os"
	"path/filepath"
	"strings"
)

// dnsResolverArgs returns bwrap args to preserve DNS resolution when /etc/resolv.conf
// is a symlink into /run (common with systemd-resolved).
//
// The sandbox mounts /run as a fresh tmpfs, which would otherwise break such
// symlinks. We fix this by bind-mounting the symlink target's parent directory
// from the host into /run inside the sandbox.
func dnsResolverArgs(debugf Debugf) []string {
	const resolvConf = "/etc/resolv.conf"

	// Follow the whole symlink chain: NixOS links /etc/resolv.conf to
	// /etc/static/resolv.conf, which links on into /run/systemd/resolve.
	resolvedPath, err := filepath.EvalSymlinks(resolvConf)
	if err != nil {
		return nil
	}

	if resolvedPath == "/run" || !strings.HasPrefix(resolvedPath, "/run/") {
		return nil
	}

	parentDir := filepath.Dir(resolvedPath)
	if parentDir == "" || parentDir == "/" {
		return nil
	}

	// Avoid mounting the entire host /run into the sandbox.
	if parentDir == "/run" {
		return nil
	}

	info, err := os.Stat(parentDir)
	if err != nil || !info.IsDir() {
		return nil
	}

	if debugf != nil {
		debugf("dns: resolv.conf resolves to %q; bind-mounting %q", resolvedPath, parentDir)
	}

	return []string{
		"--dir", parentDir,
		"--ro-bind", parentDir, parentDir,
	}
}
