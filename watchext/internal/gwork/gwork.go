// Package gwork reads Google Workspace through the user's gwork CLI, which
// holds the login: no Google Cloud project or credentials here.
package gwork

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/digiogithub/agentd/watchext"
)

// Options are the ones every gwork extension has.
func Options() []watchext.Option {
	return []watchext.Option{
		{Name: "account", Help: "Google account to use (default: gwork's)"},
		{Name: "gwork", Help: "path of the gwork program", Default: "gwork"},
	}
}

var accountRe = regexp.MustCompile(`^[^\s@-][^\s@]*@[^\s@]+$`)

// Validate checks those options.
func Validate(o map[string]string) error {
	if a := o["account"]; a != "" && !accountRe.MatchString(a) {
		return errors.New("account must be an e-mail address")
	}
	if g := o["gwork"]; strings.Contains(g, "/") && !filepath.IsAbs(g) || strings.HasPrefix(g, "-") {
		return errors.New("gwork must be a program name or an absolute path")
	}
	return nil
}

// Who names the account for the approval text.
func Who(o map[string]string) string {
	if o["account"] == "" {
		return "la cuenta por defecto de gwork"
	}
	return "la cuenta " + o["account"]
}

// JSON runs a read-only gwork command and decodes its answer into v.
func JSON(ctx context.Context, o map[string]string, v any, args ...string) error {
	argv := []string{o["gwork"], "--json"}
	if o["account"] != "" {
		argv = append(argv, "--account", o["account"])
	}
	b, err := watchext.Output(ctx, append(argv, args...)...)
	if errors.Is(err, exec.ErrNotFound) {
		return fmt.Errorf("%w (install it and run: gwork auth login)", err)
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("gwork: unexpected answer: %w", err)
	}
	return nil
}
