package server

import "testing"

func TestNormalizeGender(t *testing.T) {
	for in, want := range map[string]string{
		"FEMALE":            "FEMALE",
		"Female":            "FEMALE",
		"TransgenderFemale": "TRANSGENDER_FEMALE",
		"TRANSGENDER_MALE":  "TRANSGENDER_MALE",
		"NonBinary":         "NON_BINARY",
		"Intersex":          "INTERSEX",
		"":                  "",
	} {
		if got := NormalizeGender(in); got != want {
			t.Errorf("NormalizeGender(%q) = %q, want %q", in, got, want)
		}
	}
}
