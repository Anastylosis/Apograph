package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/doctor"
	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/pathmap"
	"github.com/Anastylosis/Apograph/internal/server"
)

func newDoctorCmd(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check both servers, SSH, the path mappings and free space",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := g.load()
			if err != nil {
				return err
			}
			src, dst, err := doctorSides(cfg, g.prompter(), false)
			if err != nil {
				return err
			}
			rep := doctor.Run(cmd.Context(), src, dst)
			rep.Checks = append([]doctor.Check{doctor.Journal(cfg.Journal)}, rep.Checks...)
			if g.json {
				if err := writeJSON(cmd.OutOrStdout(), rep); err != nil {
					return err
				}
			} else {
				for _, c := range rep.Checks {
					fmt.Fprintf(cmd.OutOrStdout(), "%-5s %-11s %-18s %s\n", c.Status, c.Side, c.Name,
						strings.ReplaceAll(c.Detail, "\n", "\n      "))
				}
			}
			if rep.Failed() {
				cmd.SilenceErrors = g.json
				return errors.New("doctor found problems")
			}
			return nil
		},
	}
}

// doctorSides are what doctor checks on each side. With look, no check
// writes anything on either host.
func doctorSides(cfg *config.Config, p config.Prompter, look bool) (src, dst doctor.Side, err error) {
	room := doctor.Folder{Label: "quarantine", Path: cfg.Quarantine.Dir}
	if cfg.Mode == modeCopy {
		room.Skip = "copy mode quarantines nothing"
	}
	src, err = doctorSide("source", cfg.Source, p, room)
	if err != nil {
		return src, dst, err
	}
	staging := doctor.Folder{Label: "staging", Path: cfg.Destination.Staging}
	library := doctor.Folder{Label: "library", Path: cfg.Layout.DestRoot}
	dst, err = doctorSide("destination", cfg.Destination, p, staging, library)
	if err != nil {
		return src, dst, err
	}
	quarantine := doctor.Folder{Label: "quarantine", Path: cfg.Quarantine.Dir}
	src.Writable = []doctor.Folder{quarantine}
	for _, root := range slices.Sorted(maps.Values(cfg.Source.Paths)) {
		src.SameFS = append(src.SameFS, [2]doctor.Folder{{Label: "library", Path: root}, quarantine})
	}
	src.Checksum = true
	src.Libraries = slices.Sorted(maps.Values(cfg.Source.Paths))
	src.Outside = []doctor.Folder{quarantine}
	src.ReadOnly, dst.ReadOnly = look, look
	target := copyTarget(cfg)
	name, login := target.String(), target.LoginCommand()
	if look {
		// ssh may add what it learns to the source host's known_hosts.
		name, login = "the destination", target.LoginCommand("StrictHostKeyChecking=yes", "UpdateHostKeys=no", "ControlMaster=no")
	}
	src.Extra = func(ctx context.Context, fs files.FS) []doctor.Check {
		return append([]doctor.Check{doctor.Login(ctx, "source", fs, name, target.Host, login)}, markerChecks(ctx, cfg, "source", fs, look)...)
	}
	dst.Writable = []doctor.Folder{staging, library}
	dst.Outside = append(dst.Outside, staging)
	if dir := cfg.Quarantine.DestinationDir; dir != "" {
		q := doctor.Folder{Label: "quarantine", Path: dir}
		dst.Writable = append(dst.Writable, q)
		dst.Outside = append(dst.Outside, q)
	}
	dst.Extra = func(ctx context.Context, fs files.FS) []doctor.Check {
		return markerChecks(ctx, cfg, "destination", fs, look)
	}
	dst.Checksum = true
	if cfg.Layout.DestRoot != "" {
		dst.Libraries = []string{cfg.Layout.DestRoot}
	}
	dst.SameFS = [][2]doctor.Folder{{staging, library}}
	if dir := cfg.Quarantine.DestinationDir; dir != "" {
		dst.SameFS = append(dst.SameFS, [2]doctor.Folder{library, {Label: "quarantine", Path: dir}})
	}
	if cfg.Extras.Links != "" {
		dst.SameFS = append(dst.SameFS, [2]doctor.Folder{library, {Label: "links", Path: cfg.Extras.Links}})
	}
	if cfg.Extras.Photos.Dir != "" {
		dst.SameFS = append(dst.SameFS, [2]doctor.Folder{staging, {Label: "photos", Path: cfg.Extras.Photos.Dir}})
	}
	return src, dst, nil
}

func doctorSide(name string, s config.Side, p config.Prompter, space ...doctor.Folder) (doctor.Side, error) {
	m, err := pathmap.New(s.Paths)
	if err != nil {
		return doctor.Side{}, fmt.Errorf("%s.paths: %w", name, err)
	}
	d := doctor.Side{
		Name: name,
		Map:  m,
		OpenServer: func(ctx context.Context) (server.Server, error) {
			return dialServer(ctx, name, s.Server, p)
		},
		Space: space,
	}
	if s.SSH.Host != "" {
		d.OpenFS = func(ctx context.Context) (files.FS, error) { return dialFS(ctx, s.SSH) }
	}
	return d, nil
}

// markerChecks says whether a run is in progress that changes files there.
func markerChecks(ctx context.Context, cfg *config.Config, side string, fs files.FS, nameless bool) []doctor.Check {
	var out []doctor.Check
	for _, m := range markers(cfg) {
		if m.side != side {
			continue
		}
		c := doctor.Check{Side: side, Name: "run marker", Status: doctor.OK, Detail: "no run in progress"}
		if held := markerCheck(ctx, fs, m.path, nameless); held != "" {
			c.Status, c.Detail = doctor.Warn, held
		}
		out = append(out, c)
	}
	return out
}
