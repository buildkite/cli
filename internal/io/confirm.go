package io

import (
	"fmt"
	"os"
	"strings"

	bkErrors "github.com/buildkite/cli/v3/internal/errors"
	"github.com/buildkite/cli/v3/internal/programstatus"
	"github.com/buildkite/cli/v3/pkg/cmd/factory"
	"github.com/charmbracelet/x/ansi"
)

// Confirm prompts the user with a yes/no question.
// It returns nil if the user confirmed. If the user declined, it returns a
// user aborted error, so the command exits non-zero.
//
// IMPORTANT: Commands using Confirm() must call f.SetGlobalFlags(cmd) in PreRunE.
// See factory.SetGlobalFlags() documentation for details.
//
// Usage:
//
//	if err := io.Confirm(f, "Do the thing?"); err != nil {
//	    return err
//	}
//	// do the thing
func Confirm(f *factory.Factory, prompt string) error {
	// Check if --yes flag is set
	if f.SkipConfirm {
		return nil
	}

	// Check if --no-input flag is set
	if f.NoInput {
		return fmt.Errorf("interactive input required but --no-input is set")
	}

	fmt.Fprintf(os.Stderr, "%s [Y/N]: ", prompt)

	unblock := programstatus.Block(ansi.ProgramStatusKindPermission, prompt)
	response, err := ReadLine()
	unblock()
	if err != nil {
		return err
	}

	response = strings.ToLower(response)
	if response != "y" && response != "yes" {
		return bkErrors.NewUserAbortedError(nil, "canceled")
	}
	return nil
}
