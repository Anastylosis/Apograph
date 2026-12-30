package cli

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"unicode"
)

// A field that holds text goes to the AI without --show-names only when its
// tag says that it can hold no name, title, path or fingerprint: names:"none".
// A new field is therefore hidden until somebody decides, and
// TestMCPEveryFieldIsDecided asks for names:"hide" or names:"none".
const namesTag = "names"

// nameless is out without the text that may hold a name. It works on a copy:
// a job's result is shown more than once.
func nameless[T any](out T) (T, error) {
	var bare T
	b, err := json.Marshal(out)
	if err == nil {
		err = json.Unmarshal(b, &bare)
	}
	if err == nil {
		strip(reflect.ValueOf(&bare).Elem())
	}
	return bare, err
}

func strip(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			strip(v.Elem())
		}
	case reflect.Slice:
		for i := range v.Len() {
			strip(v.Index(i))
		}
	case reflect.Struct:
		for i := range v.NumField() {
			f := v.Type().Field(i)
			switch {
			case !f.IsExported() && !f.Anonymous:
			case holdsText(f.Type):
				if f.Tag.Get(namesTag) != "none" {
					v.Field(i).SetZero()
				}
			default:
				strip(v.Field(i))
			}
		}
	}
}

// holdsText says whether a field is text itself, rather than a struct with
// fields of its own or a number.
func holdsText(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.String, reflect.Interface:
		return true
	case reflect.Pointer, reflect.Slice, reflect.Array:
		return holdsText(t.Elem())
	case reflect.Map:
		return holdsText(t.Key()) || holdsText(t.Elem())
	}
	return false
}

// visible spells out the characters that change what a person sees without
// being seen: line breaks and other controls, those that turn the direction
// of text around, those that take no space, and tags nothing shows.
func visible(t string) string {
	if !strings.ContainsFunc(t, unseen) {
		return t
	}
	var b strings.Builder
	for _, r := range t {
		if unseen(r) {
			fmt.Fprintf(&b, "[U+%04X]", r)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func unseen(r rune) bool {
	switch r {
	case 0x200C, 0x200D:
		// Joiners: some scripts and emoji need them.
		return false
	case 0x034F, 0x115F, 0x1160, 0x17B4, 0x17B5, 0x2028, 0x2029, 0x2800, 0x3164, 0xFFA0:
		// Separators, and letters that show as nothing.
		return true
	}
	return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r >= 0xE0000 && r <= 0xE0FFF
}
