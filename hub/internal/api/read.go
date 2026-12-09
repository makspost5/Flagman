package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"reflect"
	"strings"
	"unicode/utf8"
)

// SmallBody is the size limit of every request body except snapshots (protocol "Conventions").
const SmallBody = 64 << 10

// ErrorField writes {"error": {...}} with the offending field and details (both may be nil).
func ErrorField(w http.ResponseWriter, status int, code, message string, field *string, details map[string]any) {
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	JSON(w, status, errorBody{errorInfo{Code: code, Message: message, Field: field, Details: details}})
}

// Invalid answers 400 invalid for a field of the body.
func Invalid(w http.ResponseWriter, field, message string) {
	ErrorField(w, http.StatusBadRequest, "invalid", message, &field, nil)
}

// ReadJSON reads the request body, a JSON object, into dst (a pointer to a struct whose
// fields have json tags), by the rules of the protocol:
//
//   - Content-Type application/json, with charset=utf-8 or no parameter: else 415;
//   - at most max bytes: else 413 too_large;
//   - one JSON object in valid UTF-8 without unpaired surrogate escapes: else 400 bad_json;
//   - no fields other than dst's tags: else 400 unknown_field;
//   - the right JSON types: else 400 invalid with the field.
//
// When the body is refused ReadJSON writes the answer and returns false.
func ReadJSON(w http.ResponseWriter, r *http.Request, max int64, dst any) bool {
	_, ok := ReadJSONRaw(w, r, max, dst)
	return ok
}

// ReadJSONRaw is ReadJSON that also returns the body as it came, for requests that must be
// compared byte for byte (Idempotency-Key) or validated further.
func ReadJSONRaw(w http.ResponseWriter, r *http.Request, max int64, dst any) ([]byte, bool) {
	if !jsonMediaType(r.Header.Get("Content-Type")) {
		Error(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "the body must be application/json")
		return nil, false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, max))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			ErrorField(w, http.StatusRequestEntityTooLarge, "too_large", "the body is too large", nil,
				map[string]any{"max": max})
		} else {
			Error(w, http.StatusBadRequest, "bad_json", "the body could not be read")
		}
		return nil, false
	}
	trimmed := bytes.TrimLeft(body, " \t\r\n")
	if !utf8.Valid(body) || len(trimmed) == 0 || trimmed[0] != '{' || loneSurrogate(body) {
		Error(w, http.StatusBadRequest, "bad_json", "the body is not a JSON object in UTF-8")
		return nil, false
	}
	var fields map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(body))
	if err := dec.Decode(&fields); err != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
		Error(w, http.StatusBadRequest, "bad_json", "the body is not one JSON object")
		return nil, false
	}
	known := jsonFields(dst)
	for name := range fields {
		if !known[name] {
			name := name
			ErrorField(w, http.StatusBadRequest, "unknown_field", "the hub does not know this field", &name, nil)
			return nil, false
		}
	}
	if err := json.Unmarshal(body, dst); err != nil {
		var typeErr *json.UnmarshalTypeError
		field := ""
		if errors.As(err, &typeErr) {
			field = typeErr.Field
		}
		ErrorField(w, http.StatusBadRequest, "invalid", "a field has the wrong type", nullable(field), nil)
		return nil, false
	}
	return body, true
}

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func jsonMediaType(ct string) bool {
	mt, params, err := mime.ParseMediaType(ct)
	if err != nil || mt != "application/json" {
		return false
	}
	for k, v := range params {
		if k != "charset" || !strings.EqualFold(v, "utf-8") {
			return false
		}
	}
	return true
}

// jsonFields returns the top-level JSON names of the struct dst points to.
func jsonFields(dst any) map[string]bool {
	t := reflect.TypeOf(dst)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	names := map[string]bool{}
	for i := 0; i < t.NumField(); i++ {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if name != "" && name != "-" {
			names[name] = true
		}
	}
	return names
}

// loneSurrogate reports whether a JSON text has a \u escape of half a surrogate pair without
// its other half ("\ud800"). encoding/json would turn it into U+FFFD silently.
func loneSurrogate(b []byte) bool {
	inString := false
	for i := 0; i < len(b); i++ {
		c := b[i]
		if !inString {
			if c == '"' {
				inString = true
			}
			continue
		}
		switch c {
		case '"':
			inString = false
		case '\\':
			if i+1 >= len(b) {
				return false
			}
			if b[i+1] != 'u' {
				i++ // \" \\ \n and the like
				continue
			}
			r, ok := hex4(b, i+2)
			if !ok {
				return false // not valid JSON; the decoder says so
			}
			i += 5
			switch {
			case r >= 0xDC00 && r <= 0xDFFF:
				return true
			case r >= 0xD800 && r <= 0xDBFF:
				if i+2 >= len(b) || b[i+1] != '\\' || b[i+2] != 'u' {
					return true
				}
				low, ok := hex4(b, i+3)
				if !ok || low < 0xDC00 || low > 0xDFFF {
					return true
				}
				i += 6
			}
		}
	}
	return false
}

func hex4(b []byte, at int) (rune, bool) {
	if at+4 > len(b) {
		return 0, false
	}
	var r rune
	for _, c := range b[at : at+4] {
		r <<= 4
		switch {
		case c >= '0' && c <= '9':
			r |= rune(c - '0')
		case c >= 'a' && c <= 'f':
			r |= rune(c-'a') + 10
		case c >= 'A' && c <= 'F':
			r |= rune(c-'A') + 10
		default:
			return 0, false
		}
	}
	return r, true
}
