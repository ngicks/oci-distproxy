package distproxy

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"
)

// readConfigEnv builds the environment layer. It walks the env and envPrefix
// tags of Config, collects the present variables under their json keys and
// decodes them into a ConfigPartial. The layer goes through the decoder of
// the file.
func readConfigEnv(lookup func(string) (string, bool)) (ConfigPartial, error) {
	values, err := envValues(reflect.TypeFor[Config](), EnvPrefix, lookup)
	if err != nil {
		return ConfigPartial{}, err
	}

	return decodeConfigPartial(values)
}

func envValues(
	t reflect.Type,
	prefix string,
	lookup func(string) (string, bool),
) (map[string]any, error) {
	out := map[string]any{}

	for f := range t.Fields() {
		key, _, _ := strings.Cut(f.Tag.Get("json"), ",")

		if sub, ok := f.Tag.Lookup("envPrefix"); ok {
			values, err := envValues(f.Type, prefix+sub, lookup)
			if err != nil {
				return nil, err
			}

			if len(values) > 0 {
				out[key] = values
			}

			continue
		}

		name, ok := f.Tag.Lookup("env")
		if !ok {
			continue
		}

		v, ok := lookup(prefix + name)
		if !ok {
			continue
		}

		switch f.Type.Kind() {
		case reflect.String:
			// A shell gives the empty string for an unset variable in
			// VAR="$OTHER", so the empty string keeps the value of the
			// config file. An empty store location would otherwise select
			// another store without a word.
			if v != "" {
				out[key] = v
			}
		case reflect.Bool:
			b, err := strconv.ParseBool(v)
			if err != nil {
				return nil, fmt.Errorf("%s%s: %w", prefix, name, err)
			}

			out[key] = b
		case reflect.Slice:
			if f.Type.Elem().Kind() != reflect.String {
				return nil, fmt.Errorf("%s%s: no parser for %s", prefix, name, f.Type)
			}

			// An empty list would replace a list of a lower layer, such as
			// the narrowed trusted fingerprints of a config file, and so
			// widen the trust of gpg verify. Unset names "not given".
			items := splitList(v)
			if len(items) == 0 {
				return nil, fmt.Errorf(
					"%s%s: %q holds no item: unset the variable to keep the value "+
						"of the config file", prefix, name, v)
			}

			out[key] = items
		default:
			return nil, fmt.Errorf("%s%s: no parser for %s", prefix, name, f.Type)
		}
	}

	return out, nil
}

// splitList splits v at each comma, trims the spaces around each item and
// drops the items that are empty then.
func splitList(v string) []string {
	items := []string{}

	for item := range strings.SplitSeq(v, ",") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}

	return items
}
