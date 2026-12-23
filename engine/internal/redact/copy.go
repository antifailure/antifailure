package redact

import "reflect"

// Field names one field of a struct type.
type Field struct {
	Of   reflect.Type
	Name string
}

// Copy returns a copy of v with every piece of text in it passed through clean,
// however deep it is nested. v itself is not changed.
//
// Use it on a report before the report is rendered. Rendering escapes text and
// cuts it short, and a secret that was escaped or cut no longer looks like the
// secret a Redactor knows.
//
// It walks the value, so a field added later is covered on the day it is added.
// A field in keep is copied as it is. Keep only what a program matches on and
// what can never hold the text of an error: a Redactor also replaces the exact
// values it was given, and a development password is often the name of the
// application.
//
// It cannot reach a field that is not exported, and it does not look in bytes.
func Copy[T any](v T, clean func(string) string, keep map[Field]bool) T {
	return copyValue(reflect.ValueOf(&v).Elem(), clean, keep).Interface().(T)
}

func copyValue(v reflect.Value, clean func(string) string, keep map[Field]bool) reflect.Value {
	out := reflect.New(v.Type()).Elem()
	out.Set(v)
	switch v.Kind() {
	case reflect.String:
		out.SetString(clean(v.String()))
	case reflect.Struct:
		for i := range v.NumField() {
			f := v.Type().Field(i)
			if f.IsExported() && !keep[Field{Of: v.Type(), Name: f.Name}] {
				out.Field(i).Set(copyValue(v.Field(i), clean, keep))
			}
		}
	case reflect.Pointer:
		if !v.IsNil() {
			out.Set(reflect.New(v.Type().Elem()))
			out.Elem().Set(copyValue(v.Elem(), clean, keep))
		}
	case reflect.Interface:
		if !v.IsNil() {
			out.Set(copyValue(v.Elem(), clean, keep))
		}
	case reflect.Slice:
		if !v.IsNil() {
			out.Set(reflect.MakeSlice(v.Type(), v.Len(), v.Len()))
			for i := range v.Len() {
				out.Index(i).Set(copyValue(v.Index(i), clean, keep))
			}
		}
	case reflect.Array:
		for i := range v.Len() {
			out.Index(i).Set(copyValue(v.Index(i), clean, keep))
		}
	case reflect.Map:
		if !v.IsNil() {
			out.Set(reflect.MakeMapWithSize(v.Type(), v.Len()))
			for it := v.MapRange(); it.Next(); {
				out.SetMapIndex(copyValue(it.Key(), clean, keep), copyValue(it.Value(), clean, keep))
			}
		}
	}
	return out
}
