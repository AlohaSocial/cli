// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package api

import (
	"encoding/json"
	"reflect"
	"strings"
)

// StripControls removes the control characters a terminal acts on: ESC and the
// other C0 controls except newline and tab, DEL, and the C1 controls.
func StripControls(s string) string {
	if strings.IndexFunc(s, isControl) < 0 {
		return s
	}
	return strings.Map(func(r rune) rune {
		if isControl(r) {
			return -1
		}
		return r
	}, s)
}

func isControl(r rune) bool {
	return r < 0x20 && r != '\n' && r != '\t' || r >= 0x7f && r <= 0x9f
}

// Unmarshal is json.Unmarshal for what a server sent: every string that comes
// out is free of control characters. Names, titles, messages and links are all
// written by strangers, or by a server that may be hostile itself; doing this
// where they enter means no command can forget it. The raw JSON is untouched.
func Unmarshal(b []byte, v any) error {
	err := json.Unmarshal(b, v)
	stripValue(reflect.ValueOf(v))
	return err
}

var rawType = reflect.TypeOf(json.RawMessage(nil))

func stripValue(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			stripValue(v.Elem())
		}
	case reflect.Interface:
		if v.IsNil() {
			return
		}
		if v.Elem().Kind() == reflect.String {
			if v.CanSet() {
				v.Set(reflect.ValueOf(StripControls(v.Elem().String())))
			}
			return
		}
		stripValue(v.Elem())
	case reflect.String:
		if v.CanSet() {
			if s := v.String(); strings.IndexFunc(s, isControl) >= 0 {
				v.SetString(StripControls(s))
			}
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).IsExported() {
				stripValue(v.Field(i))
			}
		}
	case reflect.Slice, reflect.Array:
		if v.Type() == rawType || v.Type().Elem().Kind() == reflect.Uint8 {
			return
		}
		for i := 0; i < v.Len(); i++ {
			stripValue(v.Index(i))
		}
	case reflect.Map:
		clean := reflect.MakeMapWithSize(v.Type(), v.Len())
		for it := v.MapRange(); it.Next(); {
			// entries of a map cannot be changed in place
			key, val := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
			key.Set(it.Key())
			val.Set(it.Value())
			stripValue(key)
			stripValue(val)
			clean.SetMapIndex(key, val)
		}
		if v.CanSet() && !v.IsNil() {
			v.Set(clean)
		} else if !v.IsNil() {
			v.Clear()
			for it := clean.MapRange(); it.Next(); {
				v.SetMapIndex(it.Key(), it.Value())
			}
		}
	}
}
