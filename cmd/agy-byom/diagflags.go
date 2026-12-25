package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
)

// parseDiagnosticFlags parses the flags of a diagnostic subcommand.
//
// The FlagSet MUST be created with flag.ContinueOnError: a parse error has to
// reach the caller so it can be turned into exactly one JSON error object
// under --json instead of the raw parser dump (and instead of killing the
// process with os.Exit(2)).
//
// The parser's own output is suppressed, so the "flag provided but not
// defined: -x" line never lands next to the JSON error object. --help is
// reported as flag.ErrHelp: the caller prints the usage it wants (the default
// FlagSet usage on stderr, or its own help text) and exits successfully.
//
// It returns stop=true when the command must not continue: err is the parse
// error, or flag.ErrHelp when the user asked for help.
func parseDiagnosticFlags(fs *flag.FlagSet, args []string) (stop bool, err error) {
	fs.SetOutput(io.Discard)
	if perr := fs.Parse(args); perr != nil {
		return true, perr
	}
	return false, nil
}

// printFlagSetUsage prints the FlagSet's usage the way flag.ExitOnError did
// when the user asked for --help: the usage text goes to stderr and the
// command exits successfully.
func printFlagSetUsage(fs *flag.FlagSet) {
	fs.SetOutput(os.Stderr)
	fs.Usage()
}

// invalidFlagsError wraps a flag parse error with the command name, so the
// message says which command rejected the arguments.
func invalidFlagsError(name string, err error) error {
	return fmt.Errorf("%s: %w", name, err)
}

// hasJSONFlag reports whether the caller asked for machine-readable output.
// It looks at the raw arguments, so it also works when the flags could not be
// parsed at all.
func hasJSONFlag(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "--json" || a == "-json" || a == "--json=true" || a == "-json=true" {
			return true
		}
	}
	return false
}

// updateCLIError reports a failure of a CLI command: under --json exactly one
// JSON error object is printed and the command reports itself as already
// failed (errSilent), so main() does not add a second, human error line. In
// human mode the error is returned unchanged and main prints it once.
func updateCLIError(jsonOut bool, err error) error {
	if jsonOut {
		printCLIErrorJSON(err.Error())
		return errSilent
	}
	return err
}

// diagnosticFlagError turns a flag parse error into the command's failure: a
// single JSON error object under --json, the plain error in human mode.
//
// It is used by the diagnostic subcommands, which all share the same contract.
func diagnosticFlagError(jsonOut bool, name string, err error) error {
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	return updateCLIError(jsonOut, invalidFlagsError(name, err))
}
