package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/Apograph/internal/update"
	"github.com/Anastylosis/shared/semver"
)

type versionReport struct {
	Version          string  `json:"version"`
	Commit           string  `json:"commit"`
	Date             string  `json:"date"`
	Latest           *string `json:"latest"`
	UpdateAvailable  bool    `json:"updateAvailable"`
	UpdateCheckError string  `json:"updateCheckError,omitempty"`
}

func newVersionCmd(g *globals, version, commit, date string) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the version and check for a newer release",
		Long: "Print the version, and ask GitHub whether a newer release exists. Nothing is " +
			"downloaded, and a failed check is no error. `apograph --version` asks nobody.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()
			if !g.json {
				fmt.Fprintf(out, "apograph %s (%s, %s)\n", version, commit, date)
			}
			rep := versionReport{Version: version, Commit: commit, Date: date}
			latest, err := update.Latest(cmd.Context(), version)
			if err != nil {
				rep.UpdateCheckError = err.Error()
			} else {
				c, ok := semver.Compare(latest.Tag, version)
				rep.Latest, rep.UpdateAvailable = &latest.Tag, ok && c > 0
			}
			if g.json {
				return writeJSON(out, rep)
			}
			printUpdate(out, rep, latest.Note)
			return nil
		},
	}
}

func printUpdate(w io.Writer, rep versionReport, note string) {
	if rep.Latest == nil {
		fmt.Fprintf(w, "Could not check for updates: %s\n", rep.UpdateCheckError)
		return
	}
	switch c, ok := semver.Compare(*rep.Latest, rep.Version); {
	case !ok:
		fmt.Fprintf(w, "Latest release: %s (this is no release build)\n", *rep.Latest)
	case c == 0:
		fmt.Fprintln(w, "You are running the latest version.")
	case c < 0:
		fmt.Fprintf(w, "This build is newer than the latest release (%s).\n", *rep.Latest)
	default:
		fmt.Fprintf(w, "Update available: %s -> %s\n", rep.Version, *rep.Latest)
		if note != "" {
			fmt.Fprintf(w, "\n  %s\n\n", strings.ReplaceAll(note, "\n", "\n  "))
		}
		fmt.Fprintln(w, update.Page)
	}
}
