package protocol

import (
	"encoding/json"
	"reflect"
	"strings"
)

// Fields the bridge does not model are kept verbatim in each type's Extra, so
// gemini-native passthrough does not drop them. Only that dialect captures them:
// it costs a second parse, and the translating dialects never read Extra.

// CaptureNativeFields records on v, already decoded from raw, what encoding/json
// discards: unknown fields, "text":"" and "thinkingBudget":0.
func CaptureNativeFields(raw []byte, v any) error {
	return capture(raw, reflect.ValueOf(v))
}

func capture(raw []byte, v reflect.Value) error {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			return capture(raw, v.Elem())
		}
	case reflect.Slice:
		if v.Type().Elem().Kind() != reflect.Struct {
			return nil
		}
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil {
			return err
		}
		for i := range min(len(items), v.Len()) {
			if err := capture(items[i], v.Index(i)); err != nil {
				return err
			}
		}
	case reflect.Struct:
		return captureStruct(raw, v)
	}
	return nil
}

func captureStruct(raw []byte, v reflect.Value) error {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return err
	}
	// snake_case and case variants count as known: forwarding them next to the
	// camelCase field would send it twice. encoding/json does not decode
	// snake_case, so a variant sent alone is decoded here.
	fold := func(s string) string { return strings.ToLower(strings.ReplaceAll(s, "_", "")) }
	exact, folded := map[string]int{}, map[string]int{}
	for i := range v.NumField() {
		if name, _, _ := strings.Cut(v.Type().Field(i).Tag.Get("json"), ","); name != "" && name != "-" {
			exact[name], folded[fold(name)] = i, i
		}
	}
	extra := map[string]json.RawMessage{}
	for key, value := range obj {
		i, ok := exact[key]
		if !ok {
			i, ok = folded[fold(key)]
		}
		if !ok {
			extra[key] = value
			continue
		}
		name, _, _ := strings.Cut(v.Type().Field(i).Tag.Get("json"), ",")
		if _, both := obj[name]; key != name {
			if both {
				continue
			}
			if err := json.Unmarshal(value, v.Field(i).Addr().Interface()); err != nil {
				return err
			}
		}
		if err := capture(value, v.Field(i)); err != nil {
			return err
		}
	}
	if f := v.FieldByName("Extra"); f.IsValid() && len(extra) > 0 {
		f.Set(reflect.ValueOf(extra))
	}
	switch typed := v.Addr().Interface().(type) {
	case *GeminiPart:
		_, sent := obj["text"]
		typed.EmptyText = sent && typed.Text == ""
	case *GeminiThinkingConfig:
		_, sent := obj["thinkingBudget"]
		if !sent {
			_, sent = obj["thinking_budget"]
		}
		typed.ZeroBudget = sent && typed.ThinkingBudget == 0
	}
	return nil
}

func encodeExtra(v any, extra map[string]json.RawMessage) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil || len(extra) == 0 {
		return b, err
	}
	e, err := json.Marshal(extra)
	if err != nil || string(b) == "{}" {
		return e, err
	}
	return append(append(b[:len(b)-1], ','), e[1:]...), nil
}
