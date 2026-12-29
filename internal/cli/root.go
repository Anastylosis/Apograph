// Package cli is the apograph command line.
package cli

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/Apograph/internal/config"
)

type globals struct {
	configPath string
	json       bool
}

func NewRootCmd(version, commit, date string) *cobra.Command {
	g := &globals{}
	root := &cobra.Command{
		Use:           "apograph",
		Short:         "Move the curated part of one media library to another",
		Version:       fmt.Sprintf("%s (%s, %s)", version, commit, date),
		SilenceUsage:  true,
		SilenceErrors: false,
	}
	root.PersistentFlags().StringVarP(&g.configPath, "config", "c", "", "config file (default $XDG_CONFIG_HOME/apograph/config.yaml)")
	root.PersistentFlags().BoolVar(&g.json, "json", false, "print JSON; never prompt")
	root.AddCommand(newConfigCmd(g), newQuarantineCmd(g), newDoctorCmd(g), newUndoCmd(g), newPlanCmd(g), newRunCmd(g), newReplanCmd(g), newUnmatchCmd(g),
		newSyncCmd(g), newListCmd(g), newImportBatchesCmd(g), newFlattenCmd(g), newLinksCmd(g), newVersionCmd(g, version, commit, date), newMCPCmd(g, version))
	return root
}

func (g *globals) path() (string, error) {
	if g.configPath != "" {
		return config.ExpandHome(g.configPath), nil
	}
	return config.DefaultPath()
}

func (g *globals) load() (*config.Config, error) {
	p, err := g.path()
	if err != nil {
		return nil, err
	}
	c, err := config.Load(p)
	if err != nil {
		return nil, fmt.Errorf("%s: %w (create one with `apograph config init`)", p, err)
	}
	return c, nil
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
