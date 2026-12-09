package api

import (
	"strings"
	"testing"
)

func TestLoneSurrogate(t *testing.T) {
	// % stands for a backslash, so that the cases read the same in any editor.
	bs := string(rune(92))
	for in, want := range map[string]bool{
		`{"a":"x"}`:                false,
		`{"a":"%ud83d%ude00"}`:     false,
		`{"a":"%uD83D%uDE00"}`:     false,
		`{"a":"%u00e9%n%%u"}`:      false,
		`{"a":"%%ud800"}`:          false, // an escaped backslash, then text
		`{"a":"%ud800"}`:           true,
		`{"a":"%udc00"}`:           true,
		`{"a":"%ud800%u0041"}`:     true,
		`{"a":"%ud800x"}`:          true,
		`{"%ud800":1}`:             true,
		`{"a":"ok","b":"%ude00z"}`: true,
	} {
		if got := loneSurrogate([]byte(strings.ReplaceAll(in, "%", bs))); got != want {
			t.Errorf("%s: %v", in, got)
		}
	}
}

func TestJSONMediaType(t *testing.T) {
	for in, want := range map[string]bool{
		"application/json":                  true,
		"application/json; charset=utf-8":   true,
		`Application/JSON; Charset="UTF-8"`: true,
		"application/json; charset=latin1":  false,
		"application/json; x=1":             false,
		"text/json":                         false,
		"":                                  false,
	} {
		if got := jsonMediaType(in); got != want {
			t.Errorf("%q: %v", in, got)
		}
	}
}
