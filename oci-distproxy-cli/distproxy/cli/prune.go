package cli

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/prune"
)

// RenderPrune writes the report of a prune run to w: one line per file
// with its group, its path relative to the store root and its size, then a
// summary line. The summary is "nothing to remove" for an empty plan,
// "would remove ..." when nothing was changed, "removed ..." after a
// complete removal and "removal incomplete: ..." after a removal that
// failed for some files.
func RenderPrune(w io.Writer, res distproxy.PruneResult) error {
	tw := tabwriter.NewWriter(w, 0, 0, 3, ' ', 0)

	var (
		count int
		total int64
	)

	for _, g := range []struct {
		name  string
		items []prune.Item
	}{
		{"floating blob", res.Plan.Blobs},
		{"upload", res.Plan.Uploads},
		{"temporary", res.Plan.Temporary},
	} {
		for _, it := range g.items {
			count++
			total += it.Size

			_, err := fmt.Fprintf(tw, "%s\t%s\t%s\n",
				g.name, strings.TrimPrefix(it.Path, "/"), formatSize(it.Size))
			if err != nil {
				return err
			}
		}
	}

	if err := tw.Flush(); err != nil {
		return err
	}

	files := fmt.Sprintf("%d %s, %s", count, plural(count, "file", "files"), formatSize(total))

	var summary string

	switch {
	case count == 0:
		summary = "nothing to remove"
	case res.Outcome == distproxy.PruneRemoved:
		summary = "removed " + files
	case res.Outcome == distproxy.PruneIncomplete:
		// Apply does not tell which removals succeeded, so the line names
		// the planned files only.
		summary = "removal incomplete: tried to remove " + files +
			"; run again without --yes to list what is left"
	default:
		summary = "would remove " + files + "; run again with --yes to remove them"
	}

	_, err := fmt.Fprintln(w, summary)

	return err
}

// formatSize writes n in binary units with one decimal, followed by the
// exact byte count.
func formatSize(n int64) string {
	units := []string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"}

	if n < 1024 {
		return fmt.Sprintf("%d B (%d %s)", n, n, plural(n, "byte", "bytes"))
	}

	v := float64(n) / 1024
	i := 0

	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}

	return fmt.Sprintf("%.1f %s (%d bytes)", v, units[i], n)
}

func plural[T int | int64](n T, one, many string) string {
	if n == 1 {
		return one
	}

	return many
}
