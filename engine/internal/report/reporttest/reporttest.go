// Package reporttest fills a report.Run for tests that have to reach every text
// in it, including a field that is added later.
package reporttest

import (
	"fmt"
	"reflect"

	"github.com/antifailure/antifailure/engine/internal/report"
)

// Word is the text that Full puts everywhere.
const Word = "word"

// Full is a run in which every list, map and pointer has one element, every text
// is Word, every number is 1 and every flag is true.
func Full() report.Run {
	var run report.Run
	fill(reflect.ValueOf(&run).Elem())
	return run
}

func fill(v reflect.Value) {
	switch v.Kind() {
	case reflect.String:
		v.SetString(Word)
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(1)
	case reflect.Float32, reflect.Float64:
		v.SetFloat(1)
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fill(v.Elem())
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fill(v.Index(0))
	case reflect.Map:
		key, value := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
		fill(key)
		fill(value)
		v.Set(reflect.MakeMap(v.Type()))
		v.SetMapIndex(key, value)
	case reflect.Struct:
		for i := range v.NumField() {
			fill(v.Field(i))
		}
	default:
		panic(fmt.Sprintf("reporttest cannot fill a %s, so a test would miss the text in it", v.Kind()))
	}
}

// Text is one text of a run.
type Text struct {
	// Path names it, as Run.Checks[].Detail.
	Path string
	Set  func(string)
}

// Texts is every text of the run, which Set changes in place.
func Texts(run *report.Run) []Text {
	var out []Text
	walk("Run", reflect.ValueOf(run).Elem(), &out)
	return out
}

func walk(path string, v reflect.Value, out *[]Text) {
	switch v.Kind() {
	case reflect.String:
		*out = append(*out, Text{Path: path, Set: v.SetString})
	case reflect.Pointer:
		if !v.IsNil() {
			walk(path, v.Elem(), out)
		}
	case reflect.Slice:
		for i := range v.Len() {
			walk(path+"[]", v.Index(i), out)
		}
	case reflect.Map:
		for _, key := range v.MapKeys() {
			if key.Kind() == reflect.String {
				*out = append(*out, Text{Path: path + " key", Set: func(s string) {
					value := v.MapIndex(key)
					v.SetMapIndex(key, reflect.Value{})
					v.SetMapIndex(reflect.ValueOf(s).Convert(key.Type()), value)
				}})
			}
			if v.Type().Elem().Kind() == reflect.String {
				*out = append(*out, Text{Path: path + "{}", Set: func(s string) {
					v.SetMapIndex(key, reflect.ValueOf(s).Convert(v.Type().Elem()))
				}})
			}
		}
	case reflect.Struct:
		for i := range v.NumField() {
			walk(path+"."+v.Type().Field(i).Name, v.Field(i), out)
		}
	}
}
