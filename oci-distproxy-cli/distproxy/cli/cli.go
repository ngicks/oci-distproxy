// Package cli holds the CLI-presentation code of oci-distproxy: rendering
// the resolved configuration, the prune report, warnings and the exit code
// of an error. The ./cmd wiring layer calls into
// this package and returns its error; presentation logic never lives under
// ./cmd itself.
package cli

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"text/template"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
)

// RenderConfig writes the resolved configuration to w.
//
// With format == "" it writes indented JSON. Otherwise format is parsed as a
// Go text/template and executed against cfg (field paths use the Go field
// names, e.g. {{.Serve.Addr}}). Either form ends with a newline. A malformed
// or failing template is returned as an error attributed to the --format
// flag.
//
// Both forms render cfg.Redacted, so the output never shows the password or
// the query of the store url.
func RenderConfig(w io.Writer, cfg distproxy.Config, format string) error {
	cfg = cfg.Redacted()

	if format != "" {
		tmpl, err := template.New("config").Parse(format)
		if err != nil {
			return fmt.Errorf("--format: %w", err)
		}

		if err := tmpl.Execute(w, cfg); err != nil {
			return fmt.Errorf("--format: %w", err)
		}

		_, err = fmt.Fprintln(w)

		return err
	}

	b, err := json.Marshal(cfg, jsontext.WithIndent("  "))
	if err != nil {
		return err
	}

	_, err = fmt.Fprintln(w, string(b))

	return err
}

// Warnings writes each warning to w, one line each.
func Warnings(w io.Writer, warnings []error) {
	for _, warning := range warnings {
		fmt.Fprintf(w, "warning: %v\n", warning)
	}
}
