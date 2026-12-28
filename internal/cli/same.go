package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/doctor"
	"github.com/Anastylosis/Apograph/internal/steps"
	"github.com/Anastylosis/Apograph/internal/text"
)

func sameRules(c config.SameScene) steps.SameRules {
	return steps.SameRules{Default: steps.Decision(c.Mode), KeepBoth: c.KeepBoth, KeepSource: c.KeepSource, KeepDestination: c.KeepDestination}
}

// undecided says whether the config has yet to settle a pair.
func undecided(s steps.SameScene) bool { return s.Decision == steps.Ask || s.Problem != "" }

func encodeLine(e steps.Encode) string {
	var parts []string
	if e.Height > 0 {
		parts = append(parts, fmt.Sprintf("%dp", e.Height))
	}
	if e.Codec != "" {
		parts = append(parts, e.Codec)
	}
	if e.BitRate > 0 {
		parts = append(parts, fmt.Sprintf("%.1f Mbit/s", float64(e.BitRate)/1e6))
	}
	return strings.Join(append(parts, doctor.Bytes(e.Size)), ", ")
}

func verdictLine(s steps.SameScene) string {
	line := s.Why
	switch {
	case s.Better != "" && s.New:
		line = "the one coming over looks better: " + s.Why
		if s.Better == "source" {
			line = "this one looks better: " + s.Why
		}
	case s.Better != "":
		line = "the " + s.Better + "'s looks better: " + s.Why
	}
	if s.Source.Duration > 0 && s.Destination.Duration > 0 {
		line += fmt.Sprintf("; durations %.1f s and %.1f s", s.Source.Duration, s.Destination.Duration)
	}
	if s.PhashDistance >= 0 {
		line += fmt.Sprintf("; phash distance %d", s.PhashDistance)
	}
	return line
}

// printSame lists the undecided pairs side by side, with the config lines
// that settle them. Decided ones show among the files move mode quarantines.
func printSame(w io.Writer, same []steps.SameScene, mode string) {
	var open, coming []steps.SameScene
	decided := 0
	for _, s := range same {
		switch {
		case !undecided(s):
			decided++
		case s.New:
			coming = append(coming, s)
		default:
			open = append(open, s)
		}
	}
	if decided > 0 && mode != modeMove {
		fmt.Fprintf(w, "left on the source, as another encode of the scene is kept: %s\n", text.Count(decided, "file"))
	}
	if len(open) > 0 {
		fmt.Fprintln(w, "\nthe destination has these scenes in another encode; both files are left alone until same_scene in the config decides:")
		for _, s := range open {
			printPair(w, s, "destination ", "to replace the destination's:")
		}
		fmt.Fprintln(w)
	}
	if len(coming) > 0 {
		fmt.Fprintln(w, "\nof these scenes another new file comes over in this run; the source file is left alone until same_scene in the config decides:")
		for _, s := range coming {
			printPair(w, s, "coming over ", "to have it instead:          ")
		}
		fmt.Fprintln(w)
	}
}

func printPair(w io.Writer, s steps.SameScene, other, instead string) {
	fmt.Fprintf(w, "  source       %s\n               %s\n", s.Source.Path, encodeLine(s.Source))
	if s.Destination.Path != "" {
		fmt.Fprintf(w, "  %s %s\n               %s\n               %s\n", other, s.Destination.Path, encodeLine(s.Destination), verdictLine(s))
	}
	if s.Problem != "" {
		fmt.Fprintf(w, "               %s\n", s.Problem)
	}
	if s.Destination.Oshash != "" {
		fmt.Fprintf(w, "    to do without the source's:   keep_destination: {%q: %q}\n", s.Source.Oshash, s.Destination.Oshash)
	}
	if s.Destination.Path != "" {
		fmt.Fprintf(w, "    %s keep_source: [%q]\n", instead, s.Source.Oshash)
	}
	fmt.Fprintf(w, "    to bring it over as well:     keep_both: [%q]\n", s.Source.Oshash)
}

// printStale lists the files renamed behind the destination server's back.
func printStale(w io.Writer, stale []steps.Renamed) {
	for _, r := range stale {
		fmt.Fprintf(w, "RENAMED %s\n        %s\n", r.OnDisk, staleLine(r))
	}
}

func staleLine(r steps.Renamed) string {
	return fmt.Sprintf("the destination server still lists it as %s: rescan %s there; until then %s stays where it is", r.Listed, r.Folder(), r.Source)
}

// staleLines are the same for the report.
func staleLines(stale []steps.Renamed) []string {
	var out []string
	for _, r := range stale {
		out = append(out, r.OnDisk+": "+staleLine(r))
	}
	return out
}

// printHeld lists the files whose only destination copy config.ignore
// leaves out.
func printHeld(w io.Writer, held []steps.Held) {
	for _, h := range held {
		fmt.Fprintf(w, "HELD    %s\n        %s\n", h.Source, heldLine(h))
	}
}

func heldLine(h steps.Held) string {
	return "the destination's only copy, " + h.Destination + ", is held by another tool (config ignore); it stays on the source and is not brought over again"
}

func heldLines(held []steps.Held) []string {
	var out []string
	for _, h := range held {
		out = append(out, h.Source+": "+heldLine(h))
	}
	return out
}

// printReplacing lists the destination files a committed run replaces.
func printReplacing(w io.Writer, items []steps.Item) {
	for _, it := range items {
		if s := it.Replaces; s != nil && it.Conflict == "" {
			fmt.Fprintf(w, "REPLACE %s\n        %s\n   with %s\n        %s\n        %s\n",
				s.Destination.Path, encodeLine(s.Destination), s.Source.Path, encodeLine(s.Source), verdictLine(*s))
		}
	}
}

// replacedLines are what the run replaced, for the summary and the report.
func replacedLines(placed []*steps.Item) []string {
	var out []string
	for _, it := range placed {
		if s := it.Replaces; s != nil {
			out = append(out, fmt.Sprintf("%s (%s) with %s (%s)", s.Destination.Path, encodeLine(s.Destination), s.Source.Path, encodeLine(s.Source)))
		}
	}
	return out
}

// sameLines are the undecided pairs for the report.
func sameLines(same []steps.SameScene) []string {
	var out []string
	for _, s := range same {
		if !undecided(s) {
			continue
		}
		line := fmt.Sprintf("`%s` (%s, oshash %s)", s.Source.Path, encodeLine(s.Source), s.Source.Oshash)
		if s.Destination.Path != "" {
			line += fmt.Sprintf(" and `%s` (%s, oshash %s): %s", s.Destination.Path, encodeLine(s.Destination), s.Destination.Oshash, verdictLine(s))
		}
		if s.Problem != "" {
			line += "; " + s.Problem
		}
		out = append(out, line)
	}
	return out
}
