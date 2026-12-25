package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	"agy-byom/internal/antigravity"
	"agy-byom/internal/config"
)

// envVarPair is one environment variable printed by `agy-byom env`.
type envVarPair struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// buildPlainAgyEnv returns the environment exports needed to run plain `agy`
// directly against the local gateway (see #62). It uses GOOGLE_API_KEY instead
// of GEMINI_API_KEY so native Orchestrator flows are not handed a dummy
// GEMINI_API_KEY.
func buildPlainAgyEnv(base, bundlePath string) []envVarPair {
	vars := []envVarPair{
		{Key: "CLOUD_CODE_URL", Value: base},
		{Key: "GOOGLE_GEMINI_BASE_URL", Value: base},
		{Key: "AICODE_ENDPOINT_URL", Value: base},
		{Key: "GOOGLE_API_KEY", Value: "agy-byom-local"},
	}
	if bundlePath != "" {
		vars = append(vars, envVarPair{Key: "SSL_CERT_FILE", Value: bundlePath})
	}
	return vars
}

func formatShellEnv(vars []envVarPair, shell string) (string, error) {
	var b strings.Builder
	switch strings.ToLower(strings.TrimSpace(shell)) {
	case "sh", "bash", "zsh", "posix":
		for _, v := range vars {
			fmt.Fprintf(&b, "export %s=%s\n", v.Key, posixSingleQuote(v.Value))
		}
	case "fish":
		for _, v := range vars {
			fmt.Fprintf(&b, "set -gx %s %s\n", v.Key, posixSingleQuote(v.Value))
		}
	case "powershell", "pwsh", "ps":
		for _, v := range vars {
			fmt.Fprintf(&b, "$env:%s = %s\n", v.Key, psSingleQuote(v.Value))
		}
	default:
		return "", fmt.Errorf("unsupported shell %q (expected sh, bash, zsh, fish, or powershell)", shell)
	}
	return b.String(), nil
}

func posixSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func psSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func defaultEnvShell() string {
	if runtime.GOOS == "windows" {
		return "powershell"
	}
	return "sh"
}

func cmdEnv(args []string) error {
	return cmdEnvWithWriter(args, os.Stdout)
}

func cmdEnvWithWriter(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("env", flag.ContinueOnError)
	cfgPath := fs.String("config", "", "Path to config.json vault")
	shell := fs.String("shell", defaultEnvShell(), "Output format: sh (bash/zsh), fish, or powershell")
	jsonOut := fs.Bool("json", false, "Emit machine-readable JSON")
	if stop, err := parseDiagnosticFlags(fs, args); stop {
		if errors.Is(err, flag.ErrHelp) {
			printFlagSetUsage(fs)
			return nil
		}
		return diagnosticFlagError(hasJSONFlag(args), "env", err)
	}

	store, err := config.NewStore(*cfgPath)
	if err != nil {
		return updateCLIError(*jsonOut, err)
	}
	base := antigravity.EndpointBase(store.Get())
	vars := buildPlainAgyEnv(base, existingCertBundle(store.Path()))

	if *jsonOut {
		m := make(map[string]string, len(vars))
		for _, v := range vars {
			m[v.Key] = v.Value
		}
		b, err := json.MarshalIndent(map[string]any{
			"ok":  true,
			"env": m,
		}, "", "  ")
		if err != nil {
			return updateCLIError(true, err)
		}
		fmt.Fprintln(out, string(b))
		return nil
	}

	text, err := formatShellEnv(vars, *shell)
	if err != nil {
		return updateCLIError(false, err)
	}
	fmt.Fprint(out, text)
	return nil
}
