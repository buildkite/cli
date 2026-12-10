package api

import (
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// emptyArray marks a "key[]" field with no value, which sets an empty array.
type emptyArray struct{}

// parseFields builds request parameters from -f (raw) and -F (typed) flags.
// Raw fields are always strings. Typed fields convert true, false, null and
// integers, read @file and @- (stdin), and replace {org} with orgSlug.
// Keys can nest: "a[b]=v" sets an object and "a[]=v" appends to an array.
func parseFields(rawFields, typedFields []string, orgSlug string, stdin io.Reader) (map[string]any, error) {
	// Kong does not keep the order between -f and -F, so an array built from
	// both could get its values in the wrong order or the wrong objects.
	rawArrays := map[string]bool{}
	for _, f := range rawFields {
		if name, ok := arrayName(f); ok {
			rawArrays[name] = true
		}
	}
	for _, f := range typedFields {
		if name, ok := arrayName(f); ok && rawArrays[name] {
			return nil, fmt.Errorf("field %q: use only -f or only -F for the values of one array", name)
		}
	}

	params := map[string]any{}
	for _, f := range rawFields {
		key, value, ok := strings.Cut(f, "=")
		var v any = value
		if !ok {
			if !strings.HasSuffix(key, "[]") {
				return nil, fmt.Errorf("field %q requires a value separated by an '=' sign", f)
			}
			v = emptyArray{}
		}
		if err := setField(params, key, v); err != nil {
			return nil, err
		}
	}
	for _, f := range typedFields {
		key, value, ok := strings.Cut(f, "=")
		var v any
		if !ok {
			if !strings.HasSuffix(key, "[]") {
				return nil, fmt.Errorf("field %q requires a value separated by an '=' sign", f)
			}
			v = emptyArray{}
		} else {
			var err error
			if v, err = typedValue(value, orgSlug, stdin); err != nil {
				return nil, fmt.Errorf("field %q: %w", key, err)
			}
		}
		if err := setField(params, key, v); err != nil {
			return nil, err
		}
	}
	return params, nil
}

// arrayName returns the part of a field key before its first "[]".
func arrayName(field string) (string, bool) {
	key, _, _ := strings.Cut(field, "=")
	name, _, ok := strings.Cut(key, "[]")
	return name, ok
}

func typedValue(value, orgSlug string, stdin io.Reader) (any, error) {
	switch value {
	case "true":
		return true, nil
	case "false":
		return false, nil
	case "null":
		return nil, nil
	}
	if n, err := strconv.ParseInt(value, 10, 64); err == nil {
		return n, nil
	}
	if path, ok := strings.CutPrefix(value, "@"); ok {
		var b []byte
		var err error
		if path == "-" {
			b, err = io.ReadAll(stdin)
		} else {
			b, err = os.ReadFile(path)
		}
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", value, err)
		}
		return string(b), nil
	}
	return strings.ReplaceAll(value, "{org}", orgSlug), nil
}

// setField sets value at the path that key names, such as "a[b][]".
func setField(params map[string]any, key string, value any) error {
	name, rest, _ := strings.Cut(key, "[")
	if name == "" {
		return fmt.Errorf("invalid field key %q", key)
	}
	path := []string{name}
	if rest != "" {
		rest = "[" + rest
		for rest != "" {
			if !strings.HasPrefix(rest, "[") {
				return fmt.Errorf("invalid field key %q", key)
			}
			seg, after, ok := strings.Cut(rest[1:], "]")
			if !ok {
				return fmt.Errorf("invalid field key %q", key)
			}
			path = append(path, seg)
			rest = after
		}
	}
	return setPath(params, path, value, key)
}

func setPath(m map[string]any, path []string, value any, key string) error {
	name, rest := path[0], path[1:]
	if len(rest) == 0 {
		if _, ok := value.(emptyArray); ok {
			return fmt.Errorf("invalid field key %q", key)
		}
		switch m[name].(type) {
		case map[string]any, []any:
			return fmt.Errorf("field %q conflicts with an earlier field", key)
		}
		m[name] = value
		return nil
	}

	if rest[0] != "" {
		child, ok := m[name].(map[string]any)
		if !ok {
			if _, exists := m[name]; exists {
				return fmt.Errorf("field %q conflicts with an earlier field", key)
			}
			child = map[string]any{}
			m[name] = child
		}
		return setPath(child, rest, value, key)
	}

	arr, ok := m[name].([]any)
	if !ok {
		if _, exists := m[name]; exists {
			return fmt.Errorf("field %q conflicts with an earlier field", key)
		}
		arr = []any{}
	}
	if len(rest) == 1 {
		if _, ok := value.(emptyArray); !ok {
			arr = append(arr, value)
		}
		m[name] = arr
		return nil
	}

	// "a[][b]=v" adds to the last object in the array, or starts a new
	// object when the last one already has that key.
	var last map[string]any
	if n := len(arr); n > 0 {
		last, _ = arr[n-1].(map[string]any)
	}
	if _, exists := last[rest[1]]; last == nil || exists {
		last = map[string]any{}
		arr = append(arr, last)
	}
	m[name] = arr
	return setPath(last, rest[1:], value, key)
}

// addQuery adds params to the query string of endpoint and keeps the query
// that endpoint already has. Arrays use the "key[]" form, and objects of
// scalar values use the "key[sub]" form.
func addQuery(endpoint string, params map[string]any) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", fmt.Errorf("invalid endpoint %q: %w", endpoint, err)
	}
	q := url.Values{}
	for k, v := range params {
		if err := addQueryValue(q, k, v, true); err != nil {
			return "", err
		}
	}
	if encoded := q.Encode(); encoded != "" {
		if u.RawQuery != "" {
			u.RawQuery += "&"
		}
		u.RawQuery += encoded
	}
	return u.String(), nil
}

func addQueryValue(q url.Values, key string, v any, top bool) error {
	switch v := v.(type) {
	case nil:
		q.Add(key, "")
	case string:
		q.Add(key, v)
	case bool, int64:
		q.Add(key, fmt.Sprint(v))
	case []any:
		if !top {
			return fmt.Errorf("field %q: nested values are not supported in query parameters", key)
		}
		for _, item := range v {
			if err := addQueryValue(q, key+"[]", item, false); err != nil {
				return err
			}
		}
	case map[string]any:
		if !top {
			return fmt.Errorf("field %q: nested values are not supported in query parameters", key)
		}
		for sub, item := range v {
			if err := addQueryValue(q, key+"["+sub+"]", item, false); err != nil {
				return err
			}
		}
	}
	return nil
}
