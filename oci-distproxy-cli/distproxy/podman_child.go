package distproxy

import (
	"cmp"
	"context"
	"os"
	"strings"
)

// runPodmanOnce runs bin with args and conf as its registries.conf, and
// returns its exit code.
func runPodmanOnce(
	ctx context.Context,
	bin, conf string,
	args []string,
	run PodmanRun,
	plan podmanPlan,
) (int, error) {
	return runChild(ctx, childProcess{
		name:      "podman",
		bin:       bin,
		args:      args,
		env:       podmanEnv(os.Environ(), conf),
		stdin:     run.Stdin,
		stdout:    run.Stdout,
		stderr:    run.Stderr,
		termGrace: cmp.Or(plan.termGrace, podmanTermGrace),
		killGrace: cmp.Or(plan.killGrace, podmanKillGrace),
	})
}

// podmanEnv returns environ with CONTAINERS_REGISTRIES_CONF set to conf.
// It drops CONTAINERS_REGISTRIES_CONF_OVERRIDE, because podman merges that
// file on top of conf and it could undo the redirects and the blocks.
func podmanEnv(environ []string, conf string) []string {
	env := make([]string, 0, len(environ)+1)

	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if name == "CONTAINERS_REGISTRIES_CONF" || name == "CONTAINERS_REGISTRIES_CONF_OVERRIDE" {
			continue
		}

		env = append(env, kv)
	}

	return append(env, "CONTAINERS_REGISTRIES_CONF="+conf)
}
