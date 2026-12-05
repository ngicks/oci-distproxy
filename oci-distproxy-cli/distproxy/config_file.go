package distproxy

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/ngicks/kama/kamalib/pkg/fileloader"
)

// readConfigFile decodes the file at path into a fresh ConfigPartial and
// returns a warning for each key that names no field. Every format is
// decoded into plain values first and then into the partial with
// encoding/json/v2. The json tags name the keys of each format. An absent
// file gives the zero partial.
//
// A null value counts as absent and keeps the lower layer. A YAML key without
// a value is null, as is a section whose keys are all commented out. The
// recursive merge of ConfigPartial replaces a section with a null one, which
// would drop the defaults of the whole section.
func readConfigFile(path string) (ConfigPartial, []error, error) {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return ConfigPartial{}, nil, nil
	}

	dir, file := filepath.Split(path)
	if dir == "" {
		dir = "."
	}

	var raw any
	if err := fileloader.LoadFile(os.DirFS(dir), file, &raw); err != nil {
		return ConfigPartial{}, nil, fmt.Errorf("read config: %w", err)
	}

	// The unknown keys are read from the file as written, so that a
	// misspelled key without a value is warned about too.
	withNulls, err := decodeConfigPartial(raw)
	if err != nil {
		return ConfigPartial{}, nil, fmt.Errorf("parse config %q: %w", path, err)
	}

	p, err := decodeConfigPartial(dropNulls(raw))
	if err != nil {
		return ConfigPartial{}, nil, fmt.Errorf("parse config %q: %w", path, err)
	}

	return p, unknownKeys(path, withNulls), nil
}

func decodeConfigPartial(raw any) (ConfigPartial, error) {
	b, err := json.Marshal(raw)
	if err != nil {
		return ConfigPartial{}, err
	}

	var p ConfigPartial
	if err := json.Unmarshal(b, &p); err != nil {
		return ConfigPartial{}, err
	}

	return p, nil
}

// dropNulls returns v without the null members of its objects, at every
// depth. It writes to no map of v.
func dropNulls(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}

	out := make(map[string]any, len(m))

	for k, e := range m {
		if e != nil {
			out[k] = dropNulls(e)
		}
	}

	return out
}
