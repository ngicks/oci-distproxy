package cli

import (
	"fmt"
	"io"
)

// RenderVersion writes version to w as one line.
func RenderVersion(w io.Writer, version string) error {
	_, err := fmt.Fprintln(w, version)

	return err
}
