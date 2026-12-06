package cli_test

import (
	"bytes"
	"errors"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/prune"
)

func TestRenderPrune(t *testing.T) {
	plan := prune.Plan{
		Blobs:     []prune.Item{{Path: "/blobs/sha256/3f2a", Size: 1258291}},
		Uploads:   []prune.Item{{Path: "/.uploads/docker.io/library/x/6b1c/data", Size: 524288}},
		Temporary: []prune.Item{{Path: "/refset.json.ABC.tmp", Size: 1}},
	}

	items := "" +
		"floating blob   blobs/sha256/3f2a                        1.2 MiB (1258291 bytes)\n" +
		"upload          .uploads/docker.io/library/x/6b1c/data   512.0 KiB (524288 bytes)\n" +
		"temporary       refset.json.ABC.tmp                      1 B (1 byte)\n"

	for _, tc := range []struct {
		name string
		res  distproxy.PruneResult
		want string
	}{
		{
			name: "reported",
			res:  distproxy.PruneResult{Plan: plan},
			want: items + "would remove 3 files, 1.7 MiB (1782580 bytes); " +
				"run again with --yes to remove them\n",
		},
		{
			name: "removed",
			res:  distproxy.PruneResult{Plan: plan, Outcome: distproxy.PruneRemoved},
			want: items + "removed 3 files, 1.7 MiB (1782580 bytes)\n",
		},
		{
			name: "incomplete",
			res:  distproxy.PruneResult{Plan: plan, Outcome: distproxy.PruneIncomplete},
			want: items + "removal incomplete: tried to remove 3 files, 1.7 MiB (1782580 bytes); " +
				"run again without --yes to list what is left\n",
		},
		{
			name: "one file",
			res: distproxy.PruneResult{Plan: prune.Plan{
				Blobs: []prune.Item{{Path: "/sha256_aa", Size: 2048}},
			}},
			want: "floating blob   sha256_aa   2.0 KiB (2048 bytes)\n" +
				"would remove 1 file, 2.0 KiB (2048 bytes); run again with --yes to remove them\n",
		},
		{
			name: "empty",
			res:  distproxy.PruneResult{Outcome: distproxy.PruneRemoved},
			want: "nothing to remove\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := cli.RenderPrune(&buf, tc.res, nil); err != nil {
				t.Fatalf("RenderPrune: %v", err)
			}

			if got := buf.String(); got != tc.want {
				t.Errorf("RenderPrune =\n%s\nwant\n%s", got, tc.want)
			}
		})
	}
}

func TestRenderPruneError(t *testing.T) {
	plan := prune.Plan{Blobs: []prune.Item{{Path: "/sha256_aa", Size: 2048}}}
	pruneErr := errors.New("prune failed")

	for _, tc := range []struct {
		name string
		res  distproxy.PruneResult
		want string
	}{
		{
			name: "refused",
			res:  distproxy.PruneResult{Plan: plan, Outcome: distproxy.PruneReported},
			want: "",
		},
		{
			name: "incomplete",
			res:  distproxy.PruneResult{Plan: plan, Outcome: distproxy.PruneIncomplete},
			want: "floating blob   sha256_aa   2.0 KiB (2048 bytes)\n" +
				"removal incomplete: tried to remove 1 file, 2.0 KiB (2048 bytes); " +
				"run again without --yes to list what is left\n",
		},
		{
			name: "incomplete sweep of an empty plan",
			res:  distproxy.PruneResult{Outcome: distproxy.PruneIncomplete},
			want: "removal incomplete: tried to remove 0 files, 0 B (0 bytes); " +
				"run again without --yes to list what is left\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := cli.RenderPrune(&buf, tc.res, pruneErr); !errors.Is(err, pruneErr) {
				t.Errorf("RenderPrune = %v, want the error of Prune", err)
			}

			if got := buf.String(); got != tc.want {
				t.Errorf("RenderPrune =\n%s\nwant\n%s", got, tc.want)
			}
		})
	}
}
