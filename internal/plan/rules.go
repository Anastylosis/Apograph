package plan

import (
	"fmt"

	"github.com/Anastylosis/Apograph/internal/config"
)

// RulesFrom builds Rules from the config's layout, parsing its templates.
func RulesFrom(l config.Layout) (Rules, error) {
	dated, err := ParseTemplate(l.Dated)
	if err != nil {
		return Rules{}, fmt.Errorf("layout.dated: %w", err)
	}
	undated, err := ParseTemplate(l.Undated)
	if err != nil {
		return Rules{}, fmt.Errorf("layout.undated: %w", err)
	}
	return Rules{
		DestRoot: l.DestRoot, Dated: dated, Undated: undated, UnidentifiedDir: l.UnidentifiedDir,
		Brands: l.Brands, BrandStudios: l.BrandStudios, MaxPerformers: l.MaxPerformers,
		ExcludeGenders: l.ExcludeGenders, CodeMaxLen: l.CodeMaxLen, MaxNameBytes: l.MaxNameBytes,
		DurationTolerance: l.DurationTolerance, KeepDuplicates: l.KeepDuplicates, DuplicateBox: l.DuplicatesBox,
	}, nil
}
