package ai

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/stored"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/pyjson"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/pytext"
)

// An answer's JSON is read into any, with numbers as json.Number: Python tells an int from a float by how it is
// written (4 and 4.0), and so do the rules below.

// isFloatNumber says whether a JSON number is a float in Python (it has a fraction or an exponent).
func isFloatNumber(n json.Number) bool { return strings.ContainsAny(string(n), ".eE") }

// pyFloat is Python's repr of a float (str of it too).
func pyFloat(f float64) string {
	switch {
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	case math.IsNaN(f):
		return "nan"
	}
	return stored.Float(f, 64)
}

func numberFloat(n json.Number) float64 {
	f, _ := strconv.ParseFloat(string(n), 64) // out of range: ±Inf, as Python's
	return f
}

// numberText is str() of a JSON number: ints as they are, floats as repr.
func numberText(n json.Number) string {
	if isFloatNumber(n) {
		return pyFloat(numberFloat(n))
	}
	text := strings.TrimPrefix(string(n), "+")
	if text == "-0" {
		return "0"
	}
	return text
}

// truthy is Python's bool() of a decoded JSON value.
func truthy(v any) bool {
	switch v := v.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case json.Number:
		return numberFloat(v) != 0
	case []any:
		return len(v) > 0
	case map[string]any:
		return len(v) > 0
	}
	return true
}

// pyStr is Python's str() of a decoded JSON value.
func pyStr(v any) string {
	switch v := v.(type) {
	case nil:
		return "None"
	case bool:
		if v {
			return "True"
		}
		return "False"
	case string:
		return v
	case json.Number:
		return numberText(v)
	}
	return pyRepr(v)
}

// pyRepr is Python's repr() of a decoded JSON value (a dict's keys sorted: Go's maps have no order).
func pyRepr(v any) string {
	switch v := v.(type) {
	case string:
		quote := "'"
		if strings.Contains(v, "'") && !strings.Contains(v, `"`) {
			quote = `"`
		}
		escaped := strings.ReplaceAll(v, `\`, `\\`)
		escaped = strings.ReplaceAll(escaped, "\n", `\n`)
		escaped = strings.ReplaceAll(escaped, "\r", `\r`)
		escaped = strings.ReplaceAll(escaped, "\t", `\t`)
		if quote == "'" {
			escaped = strings.ReplaceAll(escaped, "'", `\'`)
		}
		return quote + escaped + quote
	case []any:
		parts := make([]string, len(v))
		for i, item := range v {
			parts[i] = pyRepr(item)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, len(keys))
		for i, k := range keys {
			parts[i] = pyRepr(k) + ": " + pyRepr(v[k])
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	return pyStr(v)
}

// str is `_str(value, limit)`: the text with its whitespace collapsed, at most limit characters; "" for none, and for
// a dict or a list.
func str(v any, limit int) string {
	switch v.(type) {
	case map[string]any, []any:
		return ""
	}
	if !truthy(v) {
		return ""
	}
	return pytext.Cut(strings.Join(pytext.Split(pyStr(v)), " "), limit)
}

// list is `_list`: what should have been a list; a lone non-blank string counts as one item, anything else as none.
func list(v any) []any {
	switch v := v.(type) {
	case []any:
		return v
	case string:
		if pytext.Strip(v) != "" {
			return []any{v}
		}
	}
	return nil
}

var pyFloatSyntax = regexp.MustCompile(`^[+-]?(\d+(_\d+)*(\.(\d+(_\d+)*)?)?|\.\d+(_\d+)*)([eE][+-]?\d+(_\d+)*)?$`)

// number is `_number(value, low, high)`: float(value) when low < it <= high, else nil. Python's float() reads numbers,
// booleans and texts like " 2_0.5 "; nothing else (and nan, infinity: never in range).
func number(v any, low, high float64) *float64 {
	var f float64
	switch v := v.(type) {
	case json.Number:
		f = numberFloat(v)
	case bool:
		if v {
			f = 1
		}
	case string:
		text := pytext.Strip(v)
		if !pyFloatSyntax.MatchString(text) {
			return nil
		}
		parsed, err := strconv.ParseFloat(strings.ReplaceAll(text, "_", ""), 64)
		if err != nil && !math.IsInf(parsed, 0) {
			return nil
		}
		f = parsed
	default:
		return nil
	}
	if low < f && f <= high {
		return &f
	}
	return nil
}

var fence = regexp.MustCompile("(?s)```(?:json)?\\s*(.*?)```")

// decode is json.loads of the text: the whole of it must be one value.
func decode(text string) (any, bool) {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, false
	}
	return v, true
}

// answerJSON is `_json`: the answer's JSON, as it is or in a code fence or between its first "{" and last "}". The
// text it was read from comes with it.
func answerJSON(answer string) (any, string, error) {
	text := pytext.Strip(answer)
	if m := fence.FindStringSubmatch(text); m != nil {
		text = pytext.Strip(m[1])
	}
	if v, ok := decode(text); ok {
		return v, text, nil
	}
	start, end := strings.Index(text, "{"), strings.LastIndex(text, "}")
	if start < 0 || end <= start {
		return nil, "", ErrFailed
	}
	text = text[start : end+1]
	v, ok := decode(text)
	if !ok {
		return nil, "", ErrFailed
	}
	return v, text, nil
}

// members are an object's members in the order they came (see pyjson.Members), their values decoded.
func members(text string) ([]string, []any, bool) {
	pairs, ok := pyjson.Members([]byte(text))
	if !ok {
		return nil, nil, false
	}
	keys := make([]string, len(pairs))
	values := make([]any, len(pairs))
	for i, p := range pairs {
		keys[i] = p.Key
		dec := json.NewDecoder(bytes.NewReader(p.Value))
		dec.UseNumber()
		if err := dec.Decode(&values[i]); err != nil {
			return nil, nil, false
		}
	}
	return keys, values, true
}

var pyIntSyntax = regexp.MustCompile(`^[+-]?\d+(_\d+)*$`)

// pyInt is int(text) of a key: surrounding whitespace, a sign and digits (single underscores between them) are fine.
func pyInt(s string) (int64, bool) {
	s = pytext.Strip(s)
	if !pyIntSyntax.MatchString(s) {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.ReplaceAll(s, "_", ""), 10, 64)
	return n, err == nil
}

// dumps is json.dumps(v, ensure_ascii=False): what is sent to the service is read as text, not stored. v is
// stored.Dumps' kind (structs in key order).
func dumps(v any) string {
	ascii, err := stored.Dumps(v)
	if err != nil {
		return "null"
	}
	var out strings.Builder
	for i := 0; i < len(ascii); i++ {
		c := ascii[i]
		if c != '\\' {
			out.WriteByte(c)
			continue
		}
		if i+1 < len(ascii) && ascii[i+1] == 'u' && i+5 < len(ascii) {
			r, err := strconv.ParseUint(ascii[i+2:i+6], 16, 32)
			if err == nil && r >= 0x80 {
				i += 5
				if r >= 0xd800 && r < 0xdc00 && i+6 < len(ascii) && ascii[i+1:i+3] == `\u` {
					if low, err := strconv.ParseUint(ascii[i+3:i+7], 16, 32); err == nil && low >= 0xdc00 && low < 0xe000 {
						r = 0x10000 + (r-0xd800)<<10 + (low - 0xdc00)
						i += 6
					}
				}
				out.WriteRune(rune(r))
				continue
			}
		}
		// An escape of ASCII: as it is, with the character it escapes
		out.WriteByte(c)
		if i+1 < len(ascii) {
			i++
			out.WriteByte(ascii[i])
		}
	}
	return out.String()
}
