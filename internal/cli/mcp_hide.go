package cli

import (
	"encoding/json"
	"reflect"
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
