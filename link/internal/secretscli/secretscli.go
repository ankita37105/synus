// Package secretscli implements `synus-secrets`: a read-only view over the
// env vault (secrets/env.json; or synus-vaultd when installed) that never prints passwords.
package secretscli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/synus/link/internal/vault"
	"github.com/synus/link/internal/vaultd"
)

// EnvPrefix returns SYNUS_SECRET_<LABEL> for a label (LABEL upper-snake).
func EnvPrefix(label string) string { return vaultd.EnvPrefix(label) }

func load(home string) ([]vault.EnvEntry, error) {
	v := &vault.Vault{Home: home}
	entries, err := v.ReadEnvEntries()
	if err != nil {
		return nil, err
	}
	return entries, nil
}

func find(entries []vault.EnvEntry, label string) (vault.EnvEntry, error) {
	for _, e := range entries {
		if strings.EqualFold(e.Label, label) || e.ID == label {
			return e, nil
		}
	}
	return vault.EnvEntry{}, fmt.Errorf("no credential with label %q (see `synus-secrets list`)", label)
}

// List prints label, site and username of each entry; never passwords.
func List(home string, out io.Writer) error {
	entries, err := load(home)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		fmt.Fprintln(out, "no credentials stored")
		return nil
	}
	fmt.Fprintf(out, "%-24s %-40s %s\n", "LABEL", "SITE", "USERNAME")
	for _, e := range entries {
		fmt.Fprintf(out, "%-24s %-40s %s\n", e.Label, e.SiteURL, e.Username)
	}
	return nil
}

// Environ returns the extra environment variables for label.
func Environ(home, label string) ([]string, error) {
	entries, err := load(home)
	if err != nil {
		return nil, err
	}
	e, err := find(entries, label)
	if err != nil {
		return nil, err
	}
	p := EnvPrefix(e.Label)
	return []string{
		p + "_USERNAME=" + e.Username,
		p + "_PASSWORD=" + e.Password,
		p + "_EXTRA=" + e.Extra,
		p + "_SITE_URL=" + e.SiteURL,
	}, nil
}

// Run executes cmd with the credential's variables in its environment and
// returns the command's exit code.
func Run(home, label string, cmd []string, stdout, stderr io.Writer) (int, error) {
	if len(cmd) == 0 {
		return 2, errors.New("usage: synus-secrets run <label> -- <command> [args...]")
	}
	extra, err := Environ(home, label)
	if err != nil {
		return 1, err
	}
	c := exec.Command(cmd[0], cmd[1:]...)
	c.Env = append(os.Environ(), extra...)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, stdout, stderr
	if err := c.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode(), nil
		}
		return 127, err
	}
	return 0, nil
}

// Main dispatches `list` / `run <label> -- cmd...` and returns the process exit code.
func Main(home string, args []string, stdout, stderr io.Writer) int {
	if vaultd.Installed() && len(args) > 0 && (args[0] == "list" || args[0] == "run") {
		// synus-vaultd is installed: values live there, never in env.json (see vaultmode.go).
		if args[0] == "list" {
			return vaultList(stdout, stderr)
		}
		return vaultRun(context.Background(), args[1:], stdout, stderr)
	}
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: synus-secrets list | run <label> -- <command> [args...]")
		return 2
	}
	switch args[0] {
	case "list":
		if err := List(home, stdout); err != nil {
			fmt.Fprintln(stderr, "error:", err)
			return 1
		}
		return 0
	case "run":
		rest := args[1:]
		if len(rest) < 1 {
			fmt.Fprintln(stderr, "usage: synus-secrets run <label> -- <command> [args...]")
			return 2
		}
		label := rest[0]
		cmd := rest[1:]
		if len(cmd) > 0 && cmd[0] == "--" {
			cmd = cmd[1:]
		}
		code, err := Run(home, label, cmd, stdout, stderr)
		if err != nil {
			fmt.Fprintln(stderr, "error:", err)
		}
		return code
	}
	fmt.Fprintf(stderr, "unknown command %q\n", args[0])
	return 2
}
