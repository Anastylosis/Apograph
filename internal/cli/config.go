package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/plan"
)

func newConfigCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{Use: "config", Short: "Create or check the config file"}

	var force bool
	var from string
	initCmd := &cobra.Command{
		Use:   "init",
		Short: "Write the default config file",
		Long: "Write the default config file, every setting with its default. --from-promote takes " +
			"the settings from the config.toml of promote.py, the script Apograph replaces, and " +
			"lists what is left to set by hand.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := g.path()
			if err != nil {
				return err
			}
			if _, err := os.Stat(p); err == nil && !force {
				return fmt.Errorf("%s exists; --force replaces it", p)
			} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			data := config.DefaultYAML()
			var notes []string
			if from != "" {
				old, err := os.ReadFile(from)
				if err != nil {
					return err
				}
				if data, notes, err = config.FromPromote(old); err != nil {
					return fmt.Errorf("%s: %w", from, err)
				}
			}
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				return err
			}
			// It may hold passwords.
			if err := os.WriteFile(p, data, 0o600); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), p)
			for _, n := range notes {
				fmt.Fprintf(cmd.ErrOrStderr(), "- %s\n", n)
			}
			return nil
		},
	}
	initCmd.Flags().BoolVar(&force, "force", false, "replace an existing file")
	initCmd.Flags().StringVar(&from, "from-promote", "", "take the settings from this config.toml of promote.py")

	checkCmd := &cobra.Command{
		Use:   "check",
		Short: "Parse and validate the config file",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := g.load()
			if err != nil {
				return err
			}
			if _, err := plan.RulesFrom(cfg.Layout); err != nil {
				return err
			}
			p, _ := g.path()
			fmt.Fprintf(cmd.OutOrStdout(), "%s: ok\n", p)
			return nil
		},
	}
	cmd.AddCommand(initCmd, checkCmd)
	return cmd
}
