package cmd

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/iamnikolie/parallel-cli/internal/config"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

var initKey string

func maskKey(k string) string {
	if k == "" {
		return "not set"
	}
	if len(k) <= 8 {
		return "set"
	}
	return "set (…" + k[len(k)-4:] + ")"
}

// resolveInitKey picks the key: --api-key flag, else PARALLEL_API_KEY, else the
// first non-empty line from r.
func resolveInitKey(flag string, r io.Reader) (string, error) {
	if flag != "" {
		return flag, nil
	}
	if env := os.Getenv("PARALLEL_API_KEY"); env != "" {
		return env, nil
	}
	line := readKeyLine(r)
	if line == "" {
		return "", fmt.Errorf("no API key provided: pipe it on stdin, set PARALLEL_API_KEY, or pass --api-key")
	}
	return line, nil
}

// readKeyLine reads the first line from r. On a terminal the input is not
// echoed, so a pasted key does not stay on screen or in the scrollback.
func readKeyLine(r io.Reader) string {
	if f, ok := r.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		defer restoreOnInterrupt(int(f.Fd()))()
		b, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(stderr)
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	line, _ := bufio.NewReader(r).ReadString('\n')
	return strings.TrimSpace(line)
}

// restoreOnInterrupt puts the terminal back if Ctrl-C or SIGTERM ends the
// process during the hidden read: ReadPassword's own restore is deferred and
// would not run, leaving the shell with echo off. The returned func stops it.
func restoreOnInterrupt(fd int) func() {
	st, err := term.GetState(fd)
	if err != nil {
		return func() {}
	}
	sig := make(chan os.Signal, 1)
	done := make(chan struct{})
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	go func() {
		select {
		case <-sig:
			term.Restore(fd, st)
			fmt.Fprintln(stderr)
			os.Exit(130)
		case <-done:
		}
	}()
	return func() {
		signal.Stop(sig)
		close(done)
	}
}

var configCmd = &cobra.Command{
	Use:   "config",
	Short: "Manage the API key and profiles",
}

var configInitCmd = &cobra.Command{
	Use:   "init",
	Short: "Save an API key (writes ~/.parallel-cli/<profile>/config.yaml, mode 0600)",
	Example: `  para config init                         # prompts; paste the key (not echoed)
  pbpaste | para config init
  printenv WORK_PARALLEL_KEY | para --config work config init`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if initKey == "" && os.Getenv("PARALLEL_API_KEY") == "" {
			fmt.Fprint(stderr, "Parallel API key (https://platform.parallel.ai): ")
		}
		key, err := resolveInitKey(initKey, stdin)
		if err != nil {
			return err
		}
		path, err := config.Save(key, profile)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Saved to %s\n", path)
		return nil
	},
}

var configShowCmd = &cobra.Command{
	Use:   "show",
	Short: "Show the active profile, base URL and key state",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := config.Load(profile)
		if err != nil {
			return err
		}
		for _, w := range c.Warnings {
			fmt.Fprintf(stderr, "! %s\n", w)
		}
		path, _ := config.Path(profile)
		source := "file"
		if os.Getenv("PARALLEL_API_KEY") != "" {
			source = "PARALLEL_API_KEY"
		}
		row := map[string]any{
			"profile":  profile,
			"file":     path,
			"base_url": c.BaseURL,
			"api_key":  maskKey(c.APIKey),
			"source":   source,
		}
		cols := []string{"profile", "file", "base_url", "api_key", "source"}
		if format() == "json" {
			return writeJSON(stdout, row)
		}
		return emitRows([]map[string]any{row}, cols)
	},
}

func init() {
	configInitCmd.Flags().StringVar(&initKey, "api-key", "", "Parallel API key; visible in the process list and shell history, so prefer stdin or PARALLEL_API_KEY")
	configCmd.AddCommand(configInitCmd, configShowCmd)
	rootCmd.AddCommand(configCmd)
}
