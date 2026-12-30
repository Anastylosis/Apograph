package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/Apograph/internal/list"
	"github.com/Anastylosis/Apograph/internal/text"
)

func newSyncCmd(g *globals) *cobra.Command {
	var commit, noIdentify, noGenerate bool
	var modes modeFlags
	var exclude []string
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Bring over what is new on the source for every entry of the list",
		Long: "Do what `apograph run` does for every performer and studio of the list at once: " +
			"copy the files the destination lacks, place them, give them metadata and rename " +
			"them by it. A name the source does not know is reported and skipped. Without " +
			"--commit it only shows what each entry would bring over. In move mode, the default, " +
			"verified originals move to quarantine.dir; --copy leaves them in place.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := g.load()
			if err != nil {
				return err
			}
			entries, err := loadList(cfg)
			if err != nil {
				return err
			}
			return bringOver(cmd, g, bringOpts{
				command: "sync", entries: entries, commit: commit, noIdentify: noIdentify, noGenerate: noGenerate, sync: true,
				modes: modes, exclude: exclude,
			})
		},
	}
	f := cmd.Flags()
	f.BoolVar(&commit, "commit", false, "carry the sync out")
	f.BoolVar(&noIdentify, "no-identify", false, "do not run Identify on the destination")
	f.BoolVar(&noGenerate, "no-generate", false, "do not have the destination generate previews and the like")
	addExclude(f, &exclude)
	modes.add(f)
	return cmd
}

func newListCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "Show the list sync works through",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := g.load()
			if err != nil {
				return err
			}
			if cfg.List == "" {
				return errors.New("the config sets no list file")
			}
			entries, err := list.Load(cfg.List)
			if err != nil {
				return err
			}
			if g.json {
				if entries == nil {
					entries = []list.Entry{}
				}
				return writeJSON(cmd.OutOrStdout(), entries)
			}
			for i := range entries {
				fmt.Fprintf(cmd.OutOrStdout(), "%3d  ", i+1)
				printList(cmd.OutOrStdout(), entries[i:i+1])
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "%s in %s\n", text.Count(len(entries), "entry"), cfg.List)
			return nil
		},
	}
	cmd.AddCommand(newListAddCmd(g))
	return cmd
}

func printList(w io.Writer, entries []list.Entry) {
	for _, e := range entries {
		fmt.Fprint(w, e)
		if e.Fallback != "" {
			fmt.Fprintf(w, "  (fallback %s)", e.Fallback)
		}
		if len(e.ExcludeStudios)+len(e.ExcludePerformers) > 0 {
			fmt.Fprintf(w, "  (except %s)", strings.Join(append(append([]string{}, e.ExcludeStudios...), e.ExcludePerformers...), ", "))
		}
		fmt.Fprintln(w)
	}
}

func newListAddCmd(g *globals) *cobra.Command {
	var sf selFlags
	cmd := &cobra.Command{
		Use:   "add",
		Short: "Add performers and studios to the list",
		Long: "Add each --performer and --studio to the list, unless it is there already. The " +
			"file's comments and order are kept. Excludes are set by editing the file.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if sf.empty() {
				return errors.New("name something with --performer or --studio")
			}
			cfg, err := g.load()
			if err != nil {
				return err
			}
			if cfg.List == "" {
				return errors.New("the config sets no list file")
			}
			added, err := list.Add(cfg.List, sf.standalone())
			if err != nil {
				return err
			}
			if g.json {
				if added == nil {
					added = []list.Entry{}
				}
				return writeJSON(cmd.OutOrStdout(), added)
			}
			printList(cmd.OutOrStdout(), added)
			fmt.Fprintf(cmd.ErrOrStderr(), "%d added to %s\n", len(added), cfg.List)
			return nil
		},
	}
	sf.add(cmd.Flags())
	return cmd
}

func newImportBatchesCmd(g *globals) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:    "import-batches DIR",
		Hidden: true, // only for libraries that came from Apograph's predecessor
		Short:  "Add old batch folders to the list",
		Long: "Read DIR/<name>/selection.json for every batch the earlier script ran and add its " +
			"performers and studios to the list, with the fallback folder the batch used. " +
			"DIR/<name>.input.json, a recording of a batch, is read too.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := g.load()
			if err != nil {
				return err
			}
			if cfg.List == "" {
				return errors.New("the config sets no list file")
			}
			batches, err := list.ReadBatches(args[0])
			if err != nil {
				return err
			}
			if len(batches) == 0 {
				return fmt.Errorf("no batches in %s (looked for */selection.json and *.input.json)", args[0])
			}
			var all []list.Entry
			for _, b := range batches {
				all = append(all, b.Entries...)
			}
			out := cmd.OutOrStdout()
			if dryRun {
				printList(out, all)
				fmt.Fprintf(cmd.ErrOrStderr(), "%s, %s; dry run: nothing written\n", text.Count(len(batches), "batch"), text.Count(len(all), "entry"))
				return nil
			}
			added, err := list.Add(cfg.List, all)
			if err != nil {
				return err
			}
			if g.json {
				if added == nil {
					added = []list.Entry{}
				}
				return writeJSON(out, added)
			}
			printList(out, added)
			fmt.Fprintf(cmd.ErrOrStderr(), "%s: %s added to %s, %d already listed or repeated\n",
				text.Count(len(batches), "batch"), text.Count(len(added), "entry"), cfg.List, len(all)-len(added))
			return nil
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print the entries without writing the list")
	return cmd
}
